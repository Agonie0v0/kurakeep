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
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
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
	if trs := parsed.Query()["tr"]; len(trs) != 1 || trs[0] != "http://tracker.example/announce" {
		t.Fatalf("expected single announce tracker in magnet tr, got %v (%q)", trs, magnet)
	}

	// Multi-tier announce-list with duplicate trackers must preserve order and deduplicate.
	announceListTorrent := []byte(
		"d" +
			"8:announce" + bencodeStr("udp://tracker1.example:1337/announce") +
			"13:announce-listll" +
			bencodeStr("udp://tracker1.example:1337/announce") +
			bencodeStr("https://tracker2.example/announce?passkey=abc&x=1") +
			"el" +
			bencodeStr("http://tracker3.example:8080/announce") +
			bencodeStr("https://tracker2.example/announce?passkey=abc&x=1") +
			"ee" +
			"4:info" + rawInfo +
			"e",
	)
	magnetWithTR, _, _, err := TorrentToMagnet(announceListTorrent)
	if err != nil {
		t.Fatalf("TorrentToMagnet(announce-list) error = %v", err)
	}
	parsedTR, err := url.Parse(magnetWithTR)
	if err != nil {
		t.Fatalf("url.Parse(%q) error = %v", magnetWithTR, err)
	}
	wantTRs := []string{
		"udp://tracker1.example:1337/announce",
		"https://tracker2.example/announce?passkey=abc&x=1",
		"http://tracker3.example:8080/announce",
	}
	gotTRs := parsedTR.Query()["tr"]
	if len(gotTRs) != len(wantTRs) {
		t.Fatalf("magnet trackers = %v, want %v (raw=%q)", gotTRs, wantTRs, magnetWithTR)
	}
	for i := range wantTRs {
		if gotTRs[i] != wantTRs[i] {
			t.Fatalf("tracker[%d] = %q, want %q", i, gotTRs[i], wantTRs[i])
		}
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
	client.http.gate.interval = 0
	ctx := context.Background()

	listRes, err := client.ListOfflineTasks(ctx)
	if err != nil {
		t.Fatalf("P115 ListOfflineTasks error = %v", err)
	}
	if listRes.Backend != "115" || listRes.QuotaTotal != 100 || listRes.QuotaRemain != 87 || len(listRes.Tasks) != 1 {
		t.Fatalf("unexpected P115 ListOfflineTasks result: %+v", listRes)
	}
	if listRes.Tasks[0].StatusText != OfflineStatusRunning || listRes.Tasks[0].Name != "one.mp4" {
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
	// Root "0", "", "/", "//" must be rejected before RPC in P115 AddOfflineURLs.
	for _, rootRef := range []string{"0", "", "/", "//", "   "} {
		if _, err := client.AddOfflineURLs(ctx, []string{"magnet:?xt=urn:btih:abc"}, rootRef); !errors.As(err, &stopErr) || !strings.Contains(err.Error(), "根目录") {
			t.Fatalf("AddOfflineURLs(%q) expected root StopRunError, got %v", rootRef, err)
		}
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

type mockCD2FullServer struct {
	mu                 sync.Mutex
	listsByPath        map[string]cd2OfflineFileListResult
	listErrors         map[string]error
	listByPathCalls    []string
	listByPathReqs     []cd2OfflineFileRequest
	listAllPages       map[string][]cd2OfflineFileListAllResult
	listAllCalls       int
	listAllReqs        []cd2OfflineFileListAllRequest
	listAllErr         error
	listAllErrByPath   map[string]error
	quotaByCloud       map[string]cd2OfflineQuotaInfo
	quotaCalls         int
	quotaReqs          []cd2OfflineQuotaRequest
	quotaErr           error
	removeReqs         []cd2RemoveOfflineFilesRequest
	removeErrByPath    map[string]error
	clearReqs          []cd2ClearOfflineFileRequest
	clearErrByPath     map[string]error
	restartReqs        []cd2RestartOfflineFileRequest
	restartResp        *cd2RestartOfflineResult
	restartErr         error
	cloudAPIs          []cd2CloudAPI
	cloudAPIsErr       error
	subFiles           map[string][]cd2File
	lastListSubReq     listSubFileRequest
	findFiles          map[string]cd2File
	findErr            error
	searchResults      []cd2File
	lastSearchReq      searchRequest
	movedReqs          []moveFileRequest
	copiedReqs         []copyFileRequest
	permDeletedReqs    []multiFileRequest
	detailProps        *cd2FileDetailProperties
	lastDetailReq      cd2FileRequest
	spaceInfo          *cd2SpaceInfo
	sharedLinkReqs     []cd2AddSharedLinkRequest
	syncStats          *cd2FileSystemChangeStatistics
	uploadedChunks     map[uint64][]byte
	closedHandles      []closeFileRequest
	nextHandle         uint64
}

func startMockCD2FullServer(t *testing.T, m *mockCD2FullServer) string {
	t.Helper()
	if m.uploadedChunks == nil {
		m.uploadedChunks = make(map[uint64][]byte)
	}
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
				MethodName: "ListOfflineFilesByPath",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2OfflineFileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.listByPathCalls = append(m.listByPathCalls, req.Path)
					m.listByPathReqs = append(m.listByPathReqs, req)
					if err, ok := m.listErrors[req.Path]; ok && err != nil {
						return nil, err
					}
					res := m.listsByPath[req.Path]
					return &res, nil
				},
			},
			{
				MethodName: "ListAllOfflineFiles",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2OfflineFileListAllRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.listAllCalls++
					m.listAllReqs = append(m.listAllReqs, req)
					if m.listAllErr != nil {
						return nil, m.listAllErr
					}
					if err, ok := m.listAllErrByPath[req.Path]; ok && err != nil {
						return nil, err
					}
					pages, ok := m.listAllPages[req.CloudName+"|"+req.CloudAccountID]
					if !ok {
						pages, ok = m.listAllPages[req.Path]
					}
					if !ok {
						return nil, status.Error(codes.Unimplemented, "offline not supported")
					}
					idx := int(req.Page) - 1
					if idx < 0 || idx >= len(pages) {
						return &cd2OfflineFileListAllResult{PageNo: req.Page, PageCount: uint32(len(pages))}, nil
					}
					out := pages[idx]
					return &out, nil
				},
			},
			{
				MethodName: "GetOfflineQuotaInfo",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2OfflineQuotaRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.quotaCalls++
					m.quotaReqs = append(m.quotaReqs, req)
					if m.quotaErr != nil {
						return nil, m.quotaErr
					}
					if q, ok := m.quotaByCloud[req.CloudName+"|"+req.CloudAccountID]; ok {
						return &q, nil
					}
					return nil, status.Error(codes.Unimplemented, "quota not supported")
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
					m.removeReqs = append(m.removeReqs, req)
					if err, ok := m.removeErrByPath[req.Path]; ok && err != nil {
						return nil, err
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
					m.clearReqs = append(m.clearReqs, req)
					if err, ok := m.clearErrByPath[req.Path]; ok && err != nil {
						return nil, err
					}
					return &cd2Empty{}, nil
				},
			},
			{
				MethodName: "RestartOfflineTask",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2RestartOfflineFileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.restartReqs = append(m.restartReqs, req)
					if m.restartErr != nil {
						return nil, m.restartErr
					}
					if m.restartResp != nil {
						r := *m.restartResp
						return &r, nil
					}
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
			{
				MethodName: "FindFileByPath",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req findFileByPathRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					if m.findErr != nil {
						return nil, m.findErr
					}
					if f, ok := m.findFiles[req.Path]; ok {
						return &f, nil
					}
					return nil, status.Error(codes.NotFound, "not found")
				},
			},
			{
				MethodName: "MoveFile",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req moveFileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.movedReqs = append(m.movedReqs, req)
					return &fileOperationResult{Success: true}, nil
				},
			},
			{
				MethodName: "CopyFile",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req copyFileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.copiedReqs = append(m.copiedReqs, req)
					return &fileOperationResult{Success: true}, nil
				},
			},
			{
				MethodName: "DeleteFilesPermanently",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req multiFileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.permDeletedReqs = append(m.permDeletedReqs, req)
					return &fileOperationResult{Success: true}, nil
				},
			},
			{
				MethodName: "GetFileDetailProperties",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2FileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.lastDetailReq = req
					if m.detailProps != nil {
						dp := *m.detailProps
						return &dp, nil
					}
					return &cd2FileDetailProperties{}, nil
				},
			},
			{
				MethodName: "GetSpaceInfo",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2FileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					if m.spaceInfo != nil {
						sp := *m.spaceInfo
						return &sp, nil
					}
					return &cd2SpaceInfo{}, nil
				},
			},
			{
				MethodName: "AddSharedLink",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2AddSharedLinkRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.sharedLinkReqs = append(m.sharedLinkReqs, req)
					return &cd2Empty{}, nil
				},
			},
			{
				MethodName: "SyncFileChangesFromCloud",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2FileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					if m.syncStats != nil {
						st := *m.syncStats
						return &st, nil
					}
					return &cd2FileSystemChangeStatistics{}, nil
				},
			},
			{
				MethodName: "CreateFile",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req createFileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.nextHandle++
					h := m.nextHandle
					m.uploadedChunks[h] = nil
					return &createFileResult{FileHandle: h}, nil
				},
			},
			{
				MethodName: "WriteToFile",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req writeFileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.uploadedChunks[req.FileHandle] = append(m.uploadedChunks[req.FileHandle], req.Buffer...)
					if req.CloseFile {
						m.closedHandles = append(m.closedHandles, closeFileRequest{FileHandle: req.FileHandle, UploadImmediately: req.UploadImmediately})
					}
					return &writeFileResult{BytesWritten: uint64(len(req.Buffer))}, nil
				},
			},
			{
				MethodName: "CloseFile",
				Handler: func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req closeFileRequest
					if err := dec(&req); err != nil {
						return nil, err
					}
					m.mu.Lock()
					defer m.mu.Unlock()
					m.closedHandles = append(m.closedHandles, req)
					return &fileOperationResult{Success: true}, nil
				},
			},
		},
		Streams: []grpc.StreamDesc{
			{
				StreamName:    "GetSubFiles",
				ServerStreams: true,
				Handler: func(_ any, stream grpc.ServerStream) error {
					var req listSubFileRequest
					if err := stream.RecvMsg(&req); err != nil {
						return err
					}
					m.mu.Lock()
					m.lastListSubReq = req
					files := append([]cd2File(nil), m.subFiles[req.Path]...)
					m.mu.Unlock()
					return stream.SendMsg(&subFilesReply{SubFiles: files})
				},
			},
			{
				StreamName:    "GetSearchResults",
				ServerStreams: true,
				Handler: func(_ any, stream grpc.ServerStream) error {
					var req searchRequest
					if err := stream.RecvMsg(&req); err != nil {
						return err
					}
					m.mu.Lock()
					m.lastSearchReq = req
					files := append([]cd2File(nil), m.searchResults...)
					m.mu.Unlock()
					return stream.SendMsg(&subFilesReply{SubFiles: files})
				},
			},
		},
	}, m)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.GracefulStop)
	return lis.Addr().String()
}

func TestCD2OfflineBaseFsApiAndFallbackToListAll(t *testing.T) {
	srv := &mockCD2FullServer{
		cloudAPIs: []cd2CloudAPI{
			{Name: "local", UserName: "loc1", Path: "/local"},
			{Name: "115", UserName: "u115", Path: "/115"},
		},
		listErrors: map[string]error{
			"/":          status.Error(codes.Unimplemented, "get_offline_files is not supported for BaseFsApi"),
			"/local":     status.Error(codes.Unimplemented, "local drive does not support offline"),
			"/115/inbox": status.Error(codes.NotFound, "not found"),
		},
		listsByPath: map[string]cd2OfflineFileListResult{
			"/115": {OfflineFiles: nil}, // empty -> triggers ListAllOfflineFiles fallback
		},
		findFiles: map[string]cd2File{
			"/115/inbox": {
				Name:         "inbox",
				FullPathName: "/115/inbox",
				IsDirectory:  true,
				CloudAPI:     &cd2CloudAPI{Name: "115", UserName: "u115", Path: "/115"},
			},
		},
		listAllPages: map[string][]cd2OfflineFileListAllResult{
			"115|u115": {
				{
					PageNo:    1,
					PageCount: 2,
					OfflineFiles: []cd2OfflineFile{
						{Name: "a.mp4", Size: 100, URL: "magnet:?xt=urn:btih:h1", Status: 1, InfoHash: "h1", ParentID: "dir-115", PercentDone: 50},
					},
				},
				{
					PageNo:    2,
					PageCount: 2,
					OfflineFiles: []cd2OfflineFile{
						{Name: "b.mp4", Size: 200, URL: "magnet:?xt=urn:btih:h2", Status: 3, InfoHash: "h2", ParentID: "dir-115", PercentDone: 10},
					},
				},
			},
		},
		quotaByCloud: map[string]cd2OfflineQuotaInfo{
			"115|u115": {Total: 100, Used: 25, Left: 75},
		},
	}
	addr := startMockCD2FullServer(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client error = %v", err)
	}
	defer client.Close()

	res, err := client.ListOfflineTasksInPaths(context.Background(), []string{"/115/inbox"})
	if err != nil {
		t.Fatalf("ListOfflineTasksInPaths error = %v", err)
	}
	if len(res.Tasks) != 1 {
		t.Fatalf("len(Tasks) = %d, want 1 (single-page): %+v", len(res.Tasks), res.Tasks)
	}
	if res.Tasks[0].CloudName != "115" || res.Tasks[0].CloudAccountID != "u115" || res.Tasks[0].ParentID != "dir-115" || res.Tasks[0].SavePath != "/115" {
		t.Fatalf("unexpected task metadata: %+v", res.Tasks[0])
	}
	if res.QuotaTotal != 100 || res.QuotaRemain != 75 || res.Quota == nil || res.Quota.Used != 25 {
		t.Fatalf("unexpected quota (must not double-count): total=%d remain=%d quota=%+v", res.QuotaTotal, res.QuotaRemain, res.Quota)
	}
	srv.mu.Lock()
	for _, p := range srv.listByPathCalls {
		if p == "/115" || p == "/115/inbox" {
			srv.mu.Unlock()
			t.Fatalf("did not expect ListOfflineFilesByPath for /115 when ListAllOfflineFiles succeeded, got %v", srv.listByPathCalls)
		}
	}
	srv.mu.Unlock()
}

func TestCD2OfflineGlobalFatalAndAllFailedErrors(t *testing.T) {
	// 1. Unauthenticated on GetAllCloudApis aborts immediately.
	srv := &mockCD2FullServer{
		cloudAPIsErr: status.Error(codes.Unauthenticated, "invalid token"),
	}
	addr := startMockCD2FullServer(t, srv)
	client, err := NewCd2Client(addr, "bad")
	if err != nil {
		t.Fatalf("NewCd2Client error = %v", err)
	}
	defer client.Close()

	var stopErr *StopRunError
	if _, err := client.ListOfflineTasksInPaths(context.Background(), []string{"/115/inbox"}); !errors.As(err, &stopErr) {
		t.Fatalf("expected StopRunError on Unauthenticated GetAllCloudApis, got %v", err)
	}

	// 2. Unauthenticated on ListAllOfflineFiles aborts immediately without falling back to ListOfflineFilesByPath.
	srv.mu.Lock()
	srv.cloudAPIsErr = nil
	srv.cloudAPIs = []cd2CloudAPI{{Name: "115", UserName: "u1", Path: "/115"}}
	srv.listAllErr = status.Error(codes.Unauthenticated, "token expired")
	srv.listByPathCalls = nil
	srv.mu.Unlock()
	if _, err := client.ListOfflineTasksInPaths(context.Background(), []string{"/115/inbox"}); !errors.As(err, &stopErr) {
		t.Fatalf("expected StopRunError on Unauthenticated ListAllOfflineFiles, got %v", err)
	}
	srv.mu.Lock()
	if len(srv.listByPathCalls) != 0 {
		srv.mu.Unlock()
		t.Fatalf("fatal ListAllOfflineFiles error must not fallback to ListOfflineFilesByPath, got %v", srv.listByPathCalls)
	}
	srv.mu.Unlock()

	// 3. Unauthenticated on fallback "/" when no cloud mounts or candidate paths exist.
	srv.mu.Lock()
	srv.cloudAPIs = nil
	srv.listAllErr = nil
	srv.listErrors = map[string]error{
		"/": status.Error(codes.Unauthenticated, "invalid token"),
	}
	srv.mu.Unlock()
	if _, err := client.ListOfflineTasks(context.Background()); !errors.As(err, &stopErr) {
		t.Fatalf("expected StopRunError on Unauthenticated root fallback, got %v", err)
	}

	// 4. All paths failing with non-fatal errors returns aggregated Chinese error.
	srv.mu.Lock()
	srv.listErrors = map[string]error{
		"/":    status.Error(codes.Unimplemented, "BaseFsApi unsupported"),
		"/115": status.Error(codes.NotFound, "path not found"),
	}
	srv.cloudAPIs = []cd2CloudAPI{{Name: "115", UserName: "u1", Path: "/115"}}
	srv.listAllErr = status.Error(codes.Unimplemented, "not implemented")
	srv.mu.Unlock()

	_, err = client.ListOfflineTasksInPaths(context.Background(), nil)
	if !errors.As(err, &stopErr) || !strings.Contains(err.Error(), "/115") {
		t.Fatalf("expected aggregated Chinese error mentioning /115, got %v", err)
	}
}

func TestCD2OfflineRestartTaskAndAddValidation(t *testing.T) {
	srv := &mockCD2FullServer{
		cloudAPIs: []cd2CloudAPI{{Name: "115", UserName: "u1", Path: "/115"}},
		findFiles: map[string]cd2File{
			"/115/inbox": {
				Name:         "inbox",
				FullPathName: "/115/inbox",
				CloudAPI:     &cd2CloudAPI{Name: "115", UserName: "u1", Path: "/115"},
			},
		},
	}
	addr := startMockCD2FullServer(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client error = %v", err)
	}
	defer client.Close()

	ctx := context.Background()

	// Root "/" and "" must be rejected before RPC.
	for _, dir := range []string{"", "/", "//"} {
		if _, err := client.AddOfflineURLs(ctx, []string{"magnet:?xt=urn:btih:abc"}, dir); err == nil || !strings.Contains(err.Error(), "根目录") {
			t.Fatalf("AddOfflineURLs(%q) expected root dir error, got %v", dir, err)
		}
	}

	// RestartOfflineTask auto-resolves cloudName/cloudAccountId from SavePath.
	err = client.RestartOfflineTask(ctx, OfflineRetryParams{
		InfoHash: "h-dead",
		URL:      "magnet:?xt=urn:btih:h-dead",
		ParentID: "p123",
		SavePath: "/115/inbox",
	})
	if err != nil {
		t.Fatalf("RestartOfflineTask error = %v", err)
	}
	srv.mu.Lock()
	req := srv.restartReqs[0]
	srv.mu.Unlock()
	if req.CloudName != "115" || req.CloudAccountID != "u1" || req.InfoHash != "h-dead" || req.ParentID != "p123" || req.Path != "/115/inbox" {
		t.Fatalf("unexpected RestartOfflineFileRequest: %+v", req)
	}

	// FileOperationResult{Success:false} fails cleanly.
	srv.mu.Lock()
	srv.restartResp = &cd2RestartOfflineResult{HasSuccess: true, Success: false, ErrorMessage: "task expired"}
	srv.mu.Unlock()
	if err := client.RestartOfflineTask(ctx, OfflineRetryParams{InfoHash: "h-dead"}); err == nil || !strings.Contains(err.Error(), "task expired") {
		t.Fatalf("expected error from FileOperationResult failure, got %v", err)
	}
}

func TestCD2ExplorerProtowireAndOps(t *testing.T) {
	// 1. Protowire round-trip for extended cd2File + new messages.
	inFile := cd2File{
		ID:                               "id-1",
		Name:                             "movie.mp4",
		FullPathName:                     "/115/inbox/movie.mp4",
		Size:                             4096,
		CreateTime:                       &cd2Timestamp{Seconds: 1700000001},
		WriteTime:                        &cd2Timestamp{Seconds: 1700000002},
		AccessTime:                       &cd2Timestamp{Seconds: 1700000003},
		CloudAPI:                         &cd2CloudAPI{Name: "115", UserName: "u1", Path: "/115", ReadOnly: false},
		IsDirectory:                      false,
		IsRoot:                           false,
		IsCloudRoot:                      false,
		CanSearch:                        true,
		HasDetailProperties:              true,
		DetailProperties:                 &cd2FileDetailProperties{TotalFileCount: 1, TotalFolderCount: 0, TotalSize: 4096, IsFaved: true, IsShared: true, OriginalPath: "/orig"},
		CanOfflineDownload:               true,
		CanAddShareLink:                  true,
		CanDeletePermanently:             true,
		FileHashes:                       map[uint32]string{1: "md5abc", 2: "sha1def", 3: "pik789"},
		CanSyncFileChangesFromCloud:      true,
		SupportOfflineDownloadManagement: true,
		ReadOnly:                         false,
	}
	var outFile cd2File
	if err := outFile.unmarshalWire(inFile.marshalWire()); err != nil {
		t.Fatalf("cd2File round-trip error = %v", err)
	}
	if outFile.CreateTime.Seconds != 1700000001 ||
		outFile.AccessTime.Seconds != 1700000003 ||
		!outFile.CanDeletePermanently ||
		!outFile.CanSyncFileChangesFromCloud ||
		outFile.FileHashes[1] != "md5abc" ||
		outFile.FileHashes[2] != "sha1def" ||
		outFile.DetailProperties == nil || !outFile.DetailProperties.IsFaved {
		t.Fatalf("cd2File round-trip mismatch: %+v", outFile)
	}

	// 2. Full Cd2Client explorer RPCs against mock gRPC server.
	srv := &mockCD2FullServer{
		subFiles: map[string][]cd2File{
			"/115/inbox": {inFile},
		},
		findFiles: map[string]cd2File{
			"/115/inbox": {
				Name:                        "inbox",
				FullPathName:                "/115/inbox",
				IsDirectory:                 true,
				CanSearch:                   true,
				CanOfflineDownload:          true,
				CanAddShareLink:             true,
				CanDeletePermanently:        true,
				CanSyncFileChangesFromCloud: true,
				HasDetailProperties:         true,
				CloudAPI:                    &cd2CloudAPI{Name: "115", UserName: "u1", Path: "/115"},
			},
			"/115/inbox/movie.mp4": inFile,
		},
		searchResults: []cd2File{inFile},
		detailProps:   &cd2FileDetailProperties{TotalFileCount: 10, TotalFolderCount: 2, TotalSize: 99999, IsFaved: true, OriginalPath: "/115/inbox"},
		spaceInfo:     &cd2SpaceInfo{TotalSpace: 1000, UsedSpace: 400, FreeSpace: 600},
		syncStats:     &cd2FileSystemChangeStatistics{CreateCount: 3, DeleteCount: 1, RenameCount: 2},
	}
	addr := startMockCD2FullServer(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client error = %v", err)
	}
	defer client.Close()
	ctx := context.Background()

	list, err := client.ListSubFiles(ctx, "/115/inbox", true)
	if err != nil || len(list) != 1 || list[0].Hashes["md5"] != "md5abc" {
		t.Fatalf("ListSubFiles = (%+v, %v)", list, err)
	}
	srv.mu.Lock()
	if !srv.lastListSubReq.ForceRefresh {
		t.Fatalf("expected ForceRefresh=true in GetSubFiles")
	}
	srv.mu.Unlock()

	info, err := client.FindFileInfo(ctx, "/115/inbox/movie.mp4")
	if err != nil || info.CloudName != "115" || info.Hashes["sha1"] != "sha1def" {
		t.Fatalf("FindFileInfo = (%+v, %v)", info, err)
	}

	found, err := client.SearchFiles(ctx, "/115", "movie", true, true)
	if err != nil || len(found) != 1 {
		t.Fatalf("SearchFiles = (%+v, %v)", found, err)
	}

	if err := client.MoveFiles(ctx, []string{"/115/inbox/movie.mp4"}, "/115/dest", CD2ConflictOverwrite, true); err != nil {
		t.Fatalf("MoveFiles error = %v", err)
	}
	srv.mu.Lock()
	mv := srv.movedReqs[0]
	srv.mu.Unlock()
	if !mv.ExplicitConflictPolicy || mv.ConflictPolicy != int32(CD2ConflictOverwrite) || !mv.MoveAcrossClouds {
		t.Fatalf("unexpected moveFileRequest: %+v", mv)
	}

	if err := client.CopyFiles(ctx, []string{"/115/inbox/movie.mp4"}, "/115/dest", CD2ConflictSkip); err != nil {
		t.Fatalf("CopyFiles error = %v", err)
	}
	if err := client.DeleteFilesPermanently(ctx, []string{"/115/inbox/movie.mp4"}); err != nil {
		t.Fatalf("DeleteFilesPermanently error = %v", err)
	}
	dp, err := client.GetFileDetailProperties(ctx, "/115/inbox", true)
	if err != nil || dp.TotalFileCount != 10 {
		t.Fatalf("GetFileDetailProperties = (%+v, %v)", dp, err)
	}
	sp, err := client.GetSpaceInfo(ctx, "/115/inbox")
	if err != nil || sp.TotalSpace != 1000 || sp.FreeSpace != 600 {
		t.Fatalf("GetSpaceInfo = (%+v, %v)", sp, err)
	}
	if err := client.AddSharedLink(ctx, "https://115.com/s/test", "abcd", "/115/inbox"); err != nil {
		t.Fatalf("AddSharedLink error = %v", err)
	}
	st, err := client.SyncFileChangesFromCloud(ctx, "/115/inbox")
	if err != nil || st.CreateCount != 3 || st.RenameCount != 2 {
		t.Fatalf("SyncFileChangesFromCloud = (%+v, %v)", st, err)
	}

	// UploadStream multi-chunk (> 512KB) + 0-byte upload.
	bigPayload := bytes.Repeat([]byte("KuraKeep"), (600*1024)/8)
	upPath, written, err := client.UploadStream(ctx, "/115/inbox", "big.bin", bytes.NewReader(bigPayload), nil)
	if err != nil || upPath != "/115/inbox/big.bin" || written != int64(len(bigPayload)) {
		t.Fatalf("UploadStream(big) = (%q, %d, %v)", upPath, written, err)
	}
	zeroPath, zeroWritten, err := client.UploadStream(ctx, "/115/inbox", "empty.txt", io.LimitReader(bytes.NewReader(nil), 0), nil)
	if err != nil || zeroPath != "/115/inbox/empty.txt" || zeroWritten != 0 {
		t.Fatalf("UploadStream(empty) = (%q, %d, %v)", zeroPath, zeroWritten, err)
	}
	srv.mu.Lock()
	gotBig := srv.uploadedChunks[1]
	closedCount := len(srv.closedHandles)
	srv.mu.Unlock()
	if !bytes.Equal(gotBig, bigPayload) || closedCount != 2 {
		t.Fatalf("UploadStream mismatch: bytesEqual=%v closedCount=%d", bytes.Equal(gotBig, bigPayload), closedCount)
	}
}

func TestCD2OfflineQueriesCandidateSubpathsAndDeduplicatesQuota(t *testing.T) {
	ctx := context.Background()

	// 1. Multiple mounts sharing the same CloudName|CloudAccountID and multiple candidate inbox subpaths
	// strictly deduplicate to ONE ListAllOfflineFiles (page 1) RPC, 0 ListOfflineFilesByPath RPCs,
	// and 0 GetOfflineQuotaInfo RPCs when Status is returned.
	srv := &mockCD2FullServer{
		cloudAPIs: []cd2CloudAPI{
			{Name: "115", UserName: "u115", Path: "/115"},
			{Name: "115", UserName: "u115", Path: "/115_mirror"},
		},
		listAllPages: map[string][]cd2OfflineFileListAllResult{
			"115|u115": {
				{
					PageNo:    1,
					PageCount: 5,
					Status:    &cd2OfflineStatus{Quota: 45, Total: 50},
					OfflineFiles: []cd2OfflineFile{
						{Name: "account_task.mp4", InfoHash: "h1", Status: 1, ParentID: "/115/mixed"},
						{Name: "done_task.mp4", InfoHash: "h2", Status: 2, PercentDone: 100, ParentID: "/115/jav"},
					},
				},
				{
					PageNo:    2,
					PageCount: 5,
					OfflineFiles: []cd2OfflineFile{
						{Name: "page2_ignored.mp4", InfoHash: "h99", Status: 2},
					},
				},
			},
		},
		quotaByCloud: map[string]cd2OfflineQuotaInfo{
			"115|u115": {Total: 50, Used: 5, Left: 45},
		},
	}
	addr := startMockCD2FullServer(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client error = %v", err)
	}
	defer client.Close()

	res, err := client.ListOfflineTasksInPathsWithForce(ctx, []string{"/115/mixed", "/115/jav", "/115/cn"}, true)
	if err != nil {
		t.Fatalf("ListOfflineTasksInPathsWithForce error = %v", err)
	}
	srv.mu.Lock()
	calls := append([]string(nil), srv.listByPathCalls...)
	qCalls := srv.quotaCalls
	laCalls := srv.listAllCalls
	srv.mu.Unlock()
	if len(calls) != 0 {
		t.Fatalf("expected 0 ListOfflineFilesByPath calls when ListAllOfflineFiles succeeds, got %v", calls)
	}
	if laCalls != 1 {
		t.Fatalf("expected exactly 1 single-page ListAllOfflineFiles call across deduplicated mounts/candidates, got %d", laCalls)
	}
	if qCalls != 0 {
		t.Fatalf("expected 0 GetOfflineQuotaInfo RPCs when ListAllOfflineFiles Status already has quota, got %d", qCalls)
	}
	if len(res.Tasks) != 2 {
		t.Fatalf("expected 2 page-1 tasks (h1, h2), got %+v", res.Tasks)
	}
	if res.QuotaTotal != 50 || res.QuotaRemain != 45 || res.Quota == nil || res.Quota.Used != 5 {
		t.Fatalf("unexpected quota: %+v", res)
	}

	// 2. When ListAllOfflineFiles fails with non-fatal error (e.g. Unimplemented), fallback calls
	// ListOfflineFilesByPath ONLY ONCE on the mount root (with ForceRefresh propagated), never scanning subpaths.
	srv2 := &mockCD2FullServer{
		cloudAPIs: []cd2CloudAPI{
			{Name: "115", UserName: "u115", Path: "/115"},
		},
		listsByPath: map[string]cd2OfflineFileListResult{
			"/115": {
				Status: &cd2OfflineStatus{Quota: 40, Total: 50},
				OfflineFiles: []cd2OfflineFile{
					{Name: "b.mp4", InfoHash: "h2", Status: 2},
				},
			},
		},
		listAllErr: status.Error(codes.Unimplemented, "listAll unavailable"),
	}
	addr2 := startMockCD2FullServer(t, srv2)
	client2, _ := NewCd2Client(addr2, "tok")
	defer client2.Close()
	client2.SetForceRefresh(true)

	res2, err := client2.ListOfflineTasksInPaths(ctx, []string{"/115/mixed", "/115/jav"})
	if err != nil || len(res2.Tasks) != 1 {
		t.Fatalf("res2 = (%+v, %v), want 1 task from mount fallback", res2, err)
	}
	srv2.mu.Lock()
	laCalls2 := srv2.listAllCalls
	reqs2 := append([]cd2OfflineFileRequest(nil), srv2.listByPathReqs...)
	srv2.mu.Unlock()
	if laCalls2 != 1 {
		t.Fatalf("expected 1 ListAllOfflineFiles attempt per account, got %d", laCalls2)
	}
	if len(reqs2) != 1 || reqs2[0].Path != "/115" || !reqs2[0].ForceRefresh {
		t.Fatalf("expected single fallback ListOfflineFilesByPath(/115, ForceRefresh=true), got %+v", reqs2)
	}

	// 3. Fallback when GetAllCloudApis fails/empty: uses ListDir("/") first; if ListDir("/") is empty,
	// deduplicates candidatePaths by root mount (/115) and skips ListAllOfflineFiles (no account info).
	srv3 := &mockCD2FullServer{
		cloudAPIsErr: status.Error(codes.Unimplemented, "no cloud apis"),
		subFiles: map[string][]cd2File{
			"/": {
				{FullPathName: "/115", Name: "115", IsDirectory: true},
				{FullPathName: "/115/sub", Name: "sub", IsDirectory: true},
			},
		},
		listsByPath: map[string]cd2OfflineFileListResult{
			"/115": {
				OfflineFiles: []cd2OfflineFile{{Name: "dir_fallback.mp4", InfoHash: "h-dir", Status: 1}},
			},
		},
	}
	addr3 := startMockCD2FullServer(t, srv3)
	client3, _ := NewCd2Client(addr3, "tok")
	defer client3.Close()

	res3, err := client3.ListOfflineTasksInPaths(ctx, []string{"/115/mixed", "/115/jav"})
	if err != nil || len(res3.Tasks) != 1 || res3.Tasks[0].InfoHash != "h-dir" {
		t.Fatalf("ListDir(/) fallback res3 = (%+v, %v)", res3, err)
	}
	srv3.mu.Lock()
	if srv3.listAllCalls != 0 || len(srv3.listByPathCalls) != 1 || srv3.listByPathCalls[0] != "/115" {
		srv3.mu.Unlock()
		t.Fatalf("expected 0 ListAllOfflineFiles calls and 1 ListOfflineFilesByPath(/115), got listAll=%d byPath=%v", srv3.listAllCalls, srv3.listByPathCalls)
	}
	// Now empty ListDir("/") too -> falls back to candidate root paths deduplicated to /115.
	srv3.subFiles = nil
	srv3.listByPathCalls = nil
	srv3.mu.Unlock()

	res3b, err := client3.ListOfflineTasksInPaths(ctx, []string{"/115/mixed", "/115/jav"})
	if err != nil || len(res3b.Tasks) != 1 || res3b.Tasks[0].InfoHash != "h-dir" {
		t.Fatalf("candidate root fallback res3b = (%+v, %v)", res3b, err)
	}
	srv3.mu.Lock()
	if len(srv3.listByPathCalls) != 1 || srv3.listByPathCalls[0] != "/115" {
		srv3.mu.Unlock()
		t.Fatalf("expected candidate roots deduplicated to single /115 call, got %v", srv3.listByPathCalls)
	}
	srv3.mu.Unlock()
}

func TestP115OfflineMaxPagesAndDuplicateBreak(t *testing.T) {
	var pageCalls []string
	tr := &mock115Transport{
		handler: func(req *http.Request, _ string) (int, string) {
			if req.URL.Path == "/app/uploadinfo" {
				return 200, `{"state":true,"errno":0,"user_id":1001,"userkey":"ukey"}`
			}
			if req.URL.Path == "/lixian/" && req.URL.Query().Get("ac") == "task_lists" {
				p := req.URL.Query().Get("page")
				pageCalls = append(pageCalls, p)
				return 200, fmt.Sprintf(`{"state":true,"page":%s,"page_count":10,"page_row":1,"total":100,"quota":90,"tasks":[{"info_hash":"h%s","name":"f%s.mp4","status":1}]}`, p, p, p)
			}
			return 404, `{"state":false}`
		},
	}
	client, err := NewP115Client("UID=1001_A1_1; CID=c1; SEID=s1", option.Agent().WithHttpClient(tr).WithVersion("27.0.5.7"))
	if err != nil {
		t.Fatalf("NewP115Client error = %v", err)
	}
	client.http.gate.interval = 0
	res, err := client.ListOfflineTasks(context.Background())
	if err != nil {
		t.Fatalf("ListOfflineTasks error = %v", err)
	}
	if p115OfflineMaxPages != 1 {
		t.Fatalf("p115OfflineMaxPages = %d, want 1", p115OfflineMaxPages)
	}
	if len(res.Tasks) != p115OfflineMaxPages || len(pageCalls) != p115OfflineMaxPages || pageCalls[0] != "1" {
		t.Fatalf("expected single page 1 call, got tasks=%d calls=%v", len(res.Tasks), pageCalls)
	}
}

func TestCD2MultiMountDeleteErrorPreservationAndClearContinue(t *testing.T) {
	var (
		mu          sync.Mutex
		clearedPaths []string
		removedPaths []string
		tasksOn115   = []cd2OfflineFile{{Name: "stuck.mp4", InfoHash: "h-stuck", Status: 2}}
		fail115Del   = true
	)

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
				MethodName: "GetAllCloudApis",
				Handler: func(_ any, _ context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2Empty
					_ = dec(&req)
					return &cd2CloudAPIList{
						APIs: []cd2CloudAPI{
							{Name: "local", UserName: "loc", Path: "/local"},
							{Name: "pikpak", UserName: "pk1", Path: "/pikpak"},
							{Name: "115", UserName: "u1", Path: "/115"},
						},
					}, nil
				},
			},
			{
				MethodName: "ListOfflineFilesByPath",
				Handler: func(_ any, _ context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2OfflineFileRequest
					_ = dec(&req)
					mu.Lock()
					defer mu.Unlock()
					switch req.Path {
					case "/", "/local":
						return nil, status.Error(codes.Unimplemented, "unsupported")
					case "/115":
						return &cd2OfflineFileListResult{OfflineFiles: append([]cd2OfflineFile(nil), tasksOn115...)}, nil
					default:
						return &cd2OfflineFileListResult{}, nil
					}
				},
			},
			{
				MethodName: "RemoveOfflineFiles",
				Handler: func(_ any, _ context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2RemoveOfflineFilesRequest
					_ = dec(&req)
					mu.Lock()
					defer mu.Unlock()
					removedPaths = append(removedPaths, req.Path)
					switch req.Path {
					case "/local":
						return nil, status.Error(codes.Unimplemented, "local unsupported")
					case "/pikpak":
						// Unrelated mount returns no-op Success: true!
						return &fileOperationResult{Success: true}, nil
					case "/115":
						if fail115Del {
							return &fileOperationResult{Success: false, ErrorMessage: "115 delete rate limited"}, nil
						}
						tasksOn115 = nil
						return &fileOperationResult{Success: true}, nil
					default:
						return &fileOperationResult{Success: true}, nil
					}
				},
			},
			{
				MethodName: "ClearOfflineFiles",
				Handler: func(_ any, _ context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
					var req cd2ClearOfflineFileRequest
					_ = dec(&req)
					mu.Lock()
					defer mu.Unlock()
					if req.Path == "/local" {
						return nil, status.Error(codes.Unimplemented, "local does not support ClearOfflineFiles")
					}
					clearedPaths = append(clearedPaths, req.Path)
					if req.Path == "/115" {
						tasksOn115 = nil
					}
					return &cd2Empty{}, nil
				},
			},
		},
	}, struct{}{})
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.GracefulStop)

	client, err := NewCd2Client(lis.Addr().String(), "tok")
	if err != nil {
		t.Fatalf("NewCd2Client: %v", err)
	}
	defer client.Close()
	ctx := context.Background()

	// 1. DeleteOfflineTasks must NOT let /pikpak's no-op Success:true swallow /115's explicit failure while h-stuck still exists!
	err = client.DeleteOfflineTasks(ctx, []string{"h-stuck"}, false)
	if err == nil || !strings.Contains(err.Error(), "115 delete rate limited") {
		t.Fatalf("expected /115 delete failure to surface instead of being swallowed by /pikpak, got %v", err)
	}

	// 2. ClearOfflineTasks must NOT break when /local returns Unimplemented; it must continue and clear /pikpak and /115!
	if err := client.ClearOfflineTasks(ctx, "done"); err != nil {
		t.Fatalf("ClearOfflineTasks error = %v", err)
	}
	mu.Lock()
	gotCleared := append([]string(nil), clearedPaths...)
	mu.Unlock()
	if len(gotCleared) != 2 || gotCleared[0] != "/pikpak" || gotCleared[1] != "/115" {
		t.Fatalf("expected ClearOfflineFiles to continue past /local Unimplemented to [/pikpak /115], got %v", gotCleared)
	}
}

func TestCD2FiltersVirtualSearchFoldersAndNormalizesSearchHits(t *testing.T) {
	ctx := context.Background()
	srv := &mockCD2FullServer{
		subFiles: map[string][]cd2File{
			"/115/日区": {
				{ID: "/115/日区/葵つかさ", Name: "葵つかさ", FullPathName: "/115/日区/葵つかさ", IsDirectory: true, IsCloudDirectory: true},
				{ID: "/115/日区/[Search]352", Name: "[Search]352", FullPathName: "/115/日区/[Search]352", IsDirectory: true, IsSearchResult: true},
				{ID: "/115/日区/[search]abc", Name: "[search]abc", FullPathName: "/115/日区/[search]abc", IsDirectory: true},
			},
			"/115/日区/葵つかさ": {
				{ID: "/115/日区/葵つかさ/SSIS-352.mp4", Name: "SSIS-352.mp4", FullPathName: "/115/日区/葵つかさ/SSIS-352.mp4", Size: 2048},
			},
		},
		searchResults: []cd2File{
			{
				ID:             "/115/日区/[Search]352",
				Name:           "[Search]352",
				FullPathName:   "/115/日区/[Search]352",
				IsDirectory:    true,
				IsSearchResult: true,
			},
			{
				ID:             "/115/日区/[Search]352/SSIS-352.mp4",
				Name:           "SSIS-352.mp4",
				FullPathName:   "/115/日区/[Search]352/SSIS-352.mp4",
				OriginalPath:   "/115/日区/葵つかさ/SSIS-352.mp4",
				Size:           2048,
				IsSearchResult: true,
			},
		},
	}
	addr := startMockCD2FullServer(t, srv)
	client, err := NewCd2Client(addr, "tok")
	if err != nil {
		t.Fatalf("NewCd2Client: %v", err)
	}
	defer client.Close()

	// 1. ListDir must filter out IsSearchResult and [Search]* virtual folders.
	entries, err := client.ListDir(ctx, "/115/日区")
	if err != nil {
		t.Fatalf("ListDir error = %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "葵つかさ" {
		t.Fatalf("ListDir should only return real folder 葵つかさ, got %+v", entries)
	}

	// 2. ListSubFiles must also filter out IsSearchResult and [Search]* virtual folders.
	subInfos, err := client.ListSubFiles(ctx, "/115/日区", false)
	if err != nil {
		t.Fatalf("ListSubFiles error = %v", err)
	}
	if len(subInfos) != 1 || subInfos[0].Name != "葵つかさ" {
		t.Fatalf("ListSubFiles should only return real folder 葵つかさ, got %+v", subInfos)
	}

	// 3. SearchFiles must preserve real search hits even if IsSearchResult=true, skip [Search]* container dirs,
	// and normalize virtual FullPathName to clean OriginalPath.
	hits, err := client.SearchFiles(ctx, "/115/日区", "352", false, true)
	if err != nil {
		t.Fatalf("SearchFiles error = %v", err)
	}
	if len(hits) != 1 || hits[0].Name != "SSIS-352.mp4" || hits[0].FullPath != "/115/日区/葵つかさ/SSIS-352.mp4" {
		t.Fatalf("unexpected SearchFiles hits: %+v", hits)
	}

	// 4. CollectResourceExcluding on local backend must also skip [Search]* folders (e.g. CD2 FUSE mount).
	localRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(localRoot, "葵つかさ"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(localRoot, "[Search]352"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localRoot, "葵つかさ", "real.mp4"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localRoot, "[Search]352", "ghost.mp4"), []byte("bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	lc, err := NewLocalClient(localRoot)
	if err != nil {
		t.Fatal(err)
	}
	collected, err := CollectResourceExcluding(ctx, lc, Entry{ID: "/", Name: "root", IsDir: true}, 4, nil)
	if err != nil {
		t.Fatalf("CollectResourceExcluding error = %v", err)
	}
	if len(collected) != 1 || collected[0].Name != "real.mp4" {
		t.Fatalf("expected CollectResourceExcluding to skip [Search]352, got %+v", collected)
	}
}

func TestCD2ScopedTokenDetectedViaFindRoot(t *testing.T) {
	ctx := context.Background()
	const scopedRoot = "/115open(19961199)"
	globalMounts := []cd2CloudAPI{
		{Name: "xunlei", UserName: "xl1", Path: "/迅雷下载"},
		{Name: "local", UserName: "s1", Path: "/ssd1"},
		{Name: "115open", UserName: "19961199", Path: scopedRoot},
		{Name: "local", UserName: "s2", Path: "/ssd2"},
		{Name: "local", UserName: "h1", Path: "/hdd1"},
		{Name: "aliyun", UserName: "ali1", Path: "/阿里云盘"},
	}
	notFoundErrs := make(map[string]error, len(globalMounts))
	for _, m := range globalMounts {
		notFoundErrs[m.Path] = status.Errorf(codes.NotFound, `find by path: "%s%s" not found under "%s"`, scopedRoot, m.Path, scopedRoot)
	}

	srv := &mockCD2FullServer{
		cloudAPIs:        globalMounts,
		listAllErrByPath: notFoundErrs,
		listErrors:       notFoundErrs,
		removeErrByPath:  notFoundErrs,
		clearErrByPath:   notFoundErrs,
		findFiles: map[string]cd2File{
			"/": {
				Name:             "",
				FullPathName:     "/",
				IsDirectory:      true,
				IsRoot:           true,
				IsCloudRoot:      true,
				IsCloudDirectory: true,
				CloudAPI:         &cd2CloudAPI{Name: "115open", UserName: "19961199", Path: scopedRoot},
			},
		},
		listAllPages: map[string][]cd2OfflineFileListAllResult{
			"115open|19961199": {
				{
					PageNo:    1,
					PageCount: 1,
					OfflineFiles: []cd2OfflineFile{
						{Name: "movie.mp4", InfoHash: "h1", Status: 1, PercentDone: 42, ParentID: scopedRoot + "/下载"},
						{Name: "root_task.mp4", InfoHash: "h2", Status: 2, PercentDone: 100, ParentID: scopedRoot},
						{Name: "opaque_task.mp4", InfoHash: "h3", Status: 1, PercentDone: 10, ParentID: "dir-opaque-123"},
					},
				},
			},
		},
		quotaByCloud: map[string]cd2OfflineQuotaInfo{
			"115open|19961199": {Total: 500, Used: 20, Left: 480},
		},
	}

	addr := startMockCD2FullServer(t, srv)
	client, err := NewCd2Client(addr, "scoped-tok")
	if err != nil {
		t.Fatalf("NewCd2Client error = %v", err)
	}
	defer client.Close()

	// Verify FindFileInfo populates IsCloudDirectory.
	rootInfo, err := client.FindFileInfo(ctx, "/")
	if err != nil || !rootInfo.IsCloudRoot || !rootInfo.IsCloudDirectory {
		t.Fatalf("FindFileInfo(/) = (%+v, %v), want IsCloudRoot=true IsCloudDirectory=true", rootInfo, err)
	}

	// 1. ListOfflineTasksInPaths probes "/" once without touching any of the 6 global mounts,
	// strips scopedRoot prefix from ParentID, and resolves quota.
	res, err := client.ListOfflineTasksInPaths(ctx, []string{"/下载", "/kurakeep"})
	if err != nil {
		t.Fatalf("ListOfflineTasksInPaths error = %v", err)
	}
	if len(res.Tasks) != 3 {
		t.Fatalf("len(Tasks) = %d, want 3: %+v", len(res.Tasks), res.Tasks)
	}
	if res.Tasks[0].SavePath != "/下载" || res.Tasks[0].CloudName != "115open" || res.Tasks[0].CloudAccountID != "19961199" {
		t.Fatalf("task[0] = %+v, want SavePath=/下载 CloudName=115open CloudAccountID=19961199", res.Tasks[0])
	}
	if res.Tasks[1].SavePath != "/" {
		t.Fatalf("task[1].SavePath = %q, want /", res.Tasks[1].SavePath)
	}
	if res.Tasks[2].SavePath != "/" {
		t.Fatalf("task[2].SavePath = %q, want /", res.Tasks[2].SavePath)
	}
	if res.QuotaTotal != 500 || res.QuotaRemain != 480 || res.Quota == nil || res.Quota.Used != 20 {
		t.Fatalf("unexpected quota: total=%d remain=%d quota=%+v", res.QuotaTotal, res.QuotaRemain, res.Quota)
	}
	srv.mu.Lock()
	if len(srv.listAllReqs) != 1 || srv.listAllReqs[0].Path != "/" || srv.listAllReqs[0].CloudName != "115open" {
		srv.mu.Unlock()
		t.Fatalf("expected single ListAllOfflineFiles(Path=/), got %+v", srv.listAllReqs)
	}
	if len(srv.listByPathCalls) != 0 {
		srv.mu.Unlock()
		t.Fatalf("expected 0 ListOfflineFilesByPath calls, got %v", srv.listByPathCalls)
	}
	srv.mu.Unlock()

	// 2. GetOfflineQuotaInfo with path "/" resolves cloud account via FindFileInfo("/").
	q, err := client.GetOfflineQuotaInfo(ctx, "", "", "/")
	if err != nil || q.Total != 500 || q.Left != 480 {
		t.Fatalf("GetOfflineQuotaInfo(/) = (%+v, %v)", q, err)
	}

	// 3. RestartOfflineTask with SavePath "/" resolves cloud account via FindFileInfo("/").
	if err := client.RestartOfflineTask(ctx, OfflineRetryParams{InfoHash: "h1", SavePath: "/"}); err != nil {
		t.Fatalf("RestartOfflineTask error = %v", err)
	}
	srv.mu.Lock()
	if len(srv.restartReqs) != 1 || srv.restartReqs[0].CloudName != "115open" || srv.restartReqs[0].CloudAccountID != "19961199" || srv.restartReqs[0].Path != "/" {
		srv.mu.Unlock()
		t.Fatalf("unexpected RestartOfflineTask req: %+v", srv.restartReqs)
	}
	srv.mu.Unlock()

	// 4. DeleteOfflineTasks sends single scoped RemoveOfflineFiles(Path="/").
	if err := client.DeleteOfflineTasks(ctx, []string{"h1"}, false); err != nil {
		t.Fatalf("DeleteOfflineTasks error = %v", err)
	}
	srv.mu.Lock()
	if len(srv.removeReqs) != 1 || srv.removeReqs[0].Path != "/" || srv.removeReqs[0].CloudName != "115open" {
		srv.mu.Unlock()
		t.Fatalf("unexpected RemoveOfflineFiles reqs: %+v", srv.removeReqs)
	}
	srv.mu.Unlock()

	// 5. ClearOfflineTasks sends single scoped ClearOfflineFiles(Path="/").
	if err := client.ClearOfflineTasks(ctx, "done"); err != nil {
		t.Fatalf("ClearOfflineTasks error = %v", err)
	}
	srv.mu.Lock()
	if len(srv.clearReqs) != 1 || srv.clearReqs[0].Path != "/" || srv.clearReqs[0].CloudName != "115open" {
		srv.mu.Unlock()
		t.Fatalf("unexpected ClearOfflineFiles reqs: %+v", srv.clearReqs)
	}
	srv.mu.Unlock()
}

func TestCD2ScopedTokenFallbackFromNotFoundUnderRoot(t *testing.T) {
	// Unit-check extractCD2NotFoundUnderRoot edge cases.
	if got := extractCD2NotFoundUnderRoot(`rpc error: code = NotFound desc = find by path: "/115open(19961199)/迅雷下载" Not Found Under "/115open(19961199)"`); got != "/115open(19961199)" {
		t.Fatalf("extractCD2NotFoundUnderRoot = %q, want /115open(19961199)", got)
	}
	if got := extractCD2NotFoundUnderRoot(`find by path: "/a" not found under "/"`); got != "" {
		t.Fatalf("extractCD2NotFoundUnderRoot(root) = %q, want empty", got)
	}
	if got := extractCD2NotFoundUnderRoot(`generic not found error`); got != "" {
		t.Fatalf("extractCD2NotFoundUnderRoot(no marker) = %q, want empty", got)
	}

	const scopedRoot = "/115open(19961199)"
	globalMounts := []cd2CloudAPI{
		{Name: "xunlei", UserName: "xl1", Path: "/迅雷下载"},
		{Name: "local", UserName: "s1", Path: "/ssd1"},
		{Name: "115open", UserName: "19961199", Path: scopedRoot},
		{Name: "local", UserName: "s2", Path: "/ssd2"},
		{Name: "local", UserName: "h1", Path: "/hdd1"},
		{Name: "aliyun", UserName: "ali1", Path: "/阿里云盘"},
	}

	modes := []struct {
		name      string
		findErr   error
		findFiles map[string]cd2File
	}{
		{
			name:    "FindFileByPath_Unimplemented",
			findErr: status.Error(codes.Unimplemented, "FindFileByPath not supported"),
		},
		{
			name: "FindFileByPath_NoCloudFlags",
			findFiles: map[string]cd2File{
				"/": {Name: "", FullPathName: "/", IsDirectory: true, IsRoot: true},
			},
		},
	}

	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			notFoundErrs := make(map[string]error, len(globalMounts))
			for _, m := range globalMounts {
				notFoundErrs[m.Path] = status.Errorf(codes.NotFound, `find by path: "%s%s" not found under "%s"`, scopedRoot, m.Path, scopedRoot)
			}
			srv := &mockCD2FullServer{
				cloudAPIs:        globalMounts,
				findErr:          tc.findErr,
				findFiles:        tc.findFiles,
				listAllErrByPath: notFoundErrs,
				listErrors:       notFoundErrs,
				removeErrByPath:  notFoundErrs,
				clearErrByPath:   notFoundErrs,
				listAllPages: map[string][]cd2OfflineFileListAllResult{
					"115open|19961199": {
						{
							PageNo:    1,
							PageCount: 1,
							Status:    &cd2OfflineStatus{Quota: 90, Total: 100},
							OfflineFiles: []cd2OfflineFile{
								{Name: "fallback.mp4", InfoHash: "h-fb", Status: 1, PercentDone: 75, ParentID: scopedRoot + "/下载"},
							},
						},
					},
				},
			}
			addr := startMockCD2FullServer(t, srv)
			client, err := NewCd2Client(addr, "scoped-tok")
			if err != nil {
				t.Fatalf("NewCd2Client error = %v", err)
			}
			defer client.Close()

			ctx := context.Background()

			// 1. ListOfflineTasksInPaths falls back to 115open|19961199 at Path="/".
			res, err := client.ListOfflineTasksInPaths(ctx, []string{"/下载"})
			if err != nil {
				t.Fatalf("ListOfflineTasksInPaths error = %v", err)
			}
			if len(res.Tasks) != 1 || res.Tasks[0].InfoHash != "h-fb" || res.Tasks[0].SavePath != "/下载" || res.Tasks[0].CloudName != "115open" || res.Tasks[0].CloudAccountID != "19961199" {
				t.Fatalf("unexpected fallback tasks: %+v", res.Tasks)
			}
			if res.QuotaTotal != 100 || res.QuotaRemain != 90 {
				t.Fatalf("unexpected fallback quota: %+v", res)
			}
			srv.mu.Lock()
			lastLA := srv.listAllReqs[len(srv.listAllReqs)-1]
			srv.mu.Unlock()
			if lastLA.Path != "/" || lastLA.CloudName != "115open" || lastLA.CloudAccountID != "19961199" {
				t.Fatalf("expected fallback ListAllOfflineFiles with Path=/ and 115open|19961199, got %+v", lastLA)
			}

			// 2. DeleteOfflineTasks retries with matched scoped target Path="/".
			if err := client.DeleteOfflineTasks(ctx, []string{"h-fb"}, false); err != nil {
				t.Fatalf("DeleteOfflineTasks fallback error = %v", err)
			}
			srv.mu.Lock()
			lastRm := srv.removeReqs[len(srv.removeReqs)-1]
			srv.mu.Unlock()
			if lastRm.Path != "/" || lastRm.CloudName != "115open" || lastRm.CloudAccountID != "19961199" {
				t.Fatalf("expected fallback RemoveOfflineFiles with Path=/ and 115open|19961199, got %+v", lastRm)
			}

			// 3. ClearOfflineTasks retries with matched scoped target Path="/".
			if err := client.ClearOfflineTasks(ctx, "done"); err != nil {
				t.Fatalf("ClearOfflineTasks fallback error = %v", err)
			}
			srv.mu.Lock()
			lastClr := srv.clearReqs[len(srv.clearReqs)-1]
			srv.mu.Unlock()
			if lastClr.Path != "/" || lastClr.CloudName != "115open" || lastClr.CloudAccountID != "19961199" {
				t.Fatalf("expected fallback ClearOfflineFiles with Path=/ and 115open|19961199, got %+v", lastClr)
			}
		})
	}
}

func TestCD2GlobalRootWithCloudFlagsNotMistakenForScopedRoot(t *testing.T) {
	ctx := context.Background()
	srv := &mockCD2FullServer{
		cloudAPIs: []cd2CloudAPI{
			{Name: "115open", UserName: "u115", Path: "/115open"},
		},
		// Real global CloudDrive2 BaseFsApi root "/" can set IsCloudRoot / IsCloudDirectory /
		// CanOfflineDownload / SupportOfflineDownloadManagement without a CloudAPI mount.
		findFiles: map[string]cd2File{
			"/": {
				Name:                             "",
				FullPathName:                     "/",
				IsDirectory:                      true,
				IsRoot:                           true,
				IsCloudRoot:                      true,
				IsCloudDirectory:                 true,
				CanOfflineDownload:               true,
				SupportOfflineDownloadManagement: true,
			},
		},
		listErrors: map[string]error{
			"/": status.Error(codes.Unimplemented, "get_offline_files is not supported for BaseFsApi"),
		},
		listAllErrByPath: map[string]error{
			"/": status.Error(codes.Unimplemented, "get_offline_files is not supported for BaseFsApi"),
		},
		listAllPages: map[string][]cd2OfflineFileListAllResult{
			"115open|u115": {
				{
					PageNo:    1,
					PageCount: 1,
					Status:    &cd2OfflineStatus{Quota: 40, Total: 50},
					OfflineFiles: []cd2OfflineFile{
						{Name: "ok.mp4", InfoHash: "h-ok", Status: 2, PercentDone: 100, ParentID: "/115open/kurakeep/download/日区"},
					},
				},
			},
		},
	}

	addr := startMockCD2FullServer(t, srv)
	client, err := NewCd2Client(addr, "global-tok")
	if err != nil {
		t.Fatalf("NewCd2Client error = %v", err)
	}
	defer client.Close()

	res, err := client.ListOfflineTasksInPaths(ctx, []string{"/115open/kurakeep/download/日区"})
	if err != nil {
		t.Fatalf("ListOfflineTasksInPaths error = %v", err)
	}
	if len(res.Tasks) != 1 || res.Tasks[0].InfoHash != "h-ok" || res.Tasks[0].SavePath != "/115open/kurakeep/download/日区" {
		t.Fatalf("unexpected tasks: %+v", res.Tasks)
	}

	snap, err := client.ListOfflineSnapshot(ctx, "/115open/kurakeep/Article", nil)
	if err != nil {
		t.Fatalf("ListOfflineSnapshot error = %v", err)
	}
	if len(snap.Tasks) != 1 || snap.Tasks[0].InfoHash != "h-ok" {
		t.Fatalf("unexpected snapshot tasks: %+v", snap.Tasks)
	}
}
