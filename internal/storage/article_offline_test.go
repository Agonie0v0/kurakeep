package storage

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/deadblue/elevengo/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestP115ArticleSnapshotPagination(t *testing.T) {
	var pages []string
	tr := &mock115Transport{handler: func(req *http.Request, _ string) (int, string) {
		if req.URL.Path == "/app/uploadinfo" {
			return 200, `{"state":true,"errno":0,"user_id":1001,"userkey":"ukey"}`
		}
		page := req.URL.Query().Get("page")
		pages = append(pages, page)
		if page == "1" {
			return 200, `{"state":true,"page":1,"page_count":2,"count":2,"total":100,"tasks":[{"info_hash":"h1","status":2}]}`
		}
		return 200, `{"state":true,"page":2,"page_count":2,"count":2,"total":100,"tasks":[{"info_hash":"h2","name":"Busy.mp4","status":1,"wp_path_id":"77"}]}`
	}}
	c, err := NewP115Client("UID=1001_A1_1; CID=c1; SEID=s1", option.Agent().WithHttpClient(tr).WithVersion("27.0.5.7"))
	if err != nil {
		t.Fatal(err)
	}
	c.http.gate.interval = 0
	res, err := c.ListOfflineSnapshot(t.Context(), "42", nil)
	if err != nil || res.SnapshotPartial || !slices.Equal(pages, []string{"1", "2"}) || len(res.Tasks) != 2 || res.Tasks[1].StatusText != OfflineStatusRunning || res.Tasks[1].DirID != "77" {
		t.Fatalf("pages=%v snapshot=%+v err=%v", pages, res, err)
	}
}

func TestArticleSnapshotPageBudgetAndInvalidPages(t *testing.T) {
	var calls int
	res, err := readOfflineSnapshot(t.Context(), "115", func(page int) (offlinePage, error) {
		calls++
		return offlinePage{index: page, pages: 5000, tasks: []OfflineTask{{InfoHash: fmt.Sprint(page), Status: 2}}}, nil
	})
	if err != nil || !res.SnapshotPartial || calls != offlineSnapshotPages || len(res.Tasks) != calls {
		t.Fatalf("calls=%d snapshot=%+v err=%v", calls, res, err)
	}
	for _, mode := range []string{"duplicate", "empty", "wrong page", "error"} {
		t.Run(mode, func(t *testing.T) {
			res, err := readOfflineSnapshot(t.Context(), "115", func(page int) (offlinePage, error) {
				p := offlinePage{index: page, total: 2, tasks: []OfflineTask{{InfoHash: "a"}}}
				if page > 1 {
					switch mode {
					case "empty":
						p.tasks = nil
					case "wrong page":
						p.index, p.tasks[0].InfoHash = 1, "b"
					case "error":
						return offlinePage{}, fmt.Errorf("page unavailable")
					}
				}
				return p, nil
			})
			if err == nil || len(res.Tasks) != 0 {
				t.Fatalf("expected incomplete page to fail, got %+v err=%v", res, err)
			}
		})
	}
}

func TestCD2ArticleSnapshotChecksRequiredMount(t *testing.T) {
	srv := &mockCD2FullServer{
		cloudAPIs: []cd2CloudAPI{
			{Name: "115", UserName: "ordinary", Path: "/cloud"},
			{Name: "115", UserName: "article", Path: "/cloud/115"},
		},
		listAllPages: map[string][]cd2OfflineFileListAllResult{
			"115|ordinary": {{PageNo: 1, PageCount: 20, OfflineFiles: []cd2OfflineFile{{Name: "Other.mp4", Status: 1}}}},
			"115|article": {
				{PageNo: 1, PageCount: 2, OfflineFiles: []cd2OfflineFile{{Name: "Done.mp4", Status: 2}}},
				{PageNo: 2, PageCount: 2, OfflineFiles: []cd2OfflineFile{{Name: "Busy.mp4", Status: 1}}},
			},
		},
	}
	c, err := NewCd2Client(startMockCD2FullServer(t, srv), "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	const root = "/cloud/115/Article"
	others := []string{"/cloud/ordinary", "/cloud/115/another"}
	res, err := c.ListOfflineSnapshot(t.Context(), root, others)
	if err != nil || res.SnapshotPartial || len(res.Tasks) != 3 || res.Tasks[1].Name != "Busy.mp4" || res.Tasks[1].SavePath != "/cloud/115" || res.Tasks[1].StatusText != OfflineStatusRunning {
		t.Fatalf("snapshot=%+v err=%v", res, err)
	}
	srv.mu.Lock()
	calls := srv.listAllCalls
	srv.listAllPages["115|article"] = srv.listAllPages["115|article"][:1]
	srv.mu.Unlock()
	if calls != 3 {
		t.Fatalf("expected two Article pages and one ordinary page, got %d", calls)
	}
	if _, err := c.ListOfflineSnapshot(t.Context(), root, others); err == nil {
		t.Fatal("an empty second page must not fall back to a successful path query")
	}
	srv.mu.Lock()
	delete(srv.listAllPages, "115|article") // legacy unpaged RPC only
	srv.listErrors = map[string]error{"/cloud/115": status.Error(codes.NotFound, "missing mount")}
	srv.mu.Unlock()
	if _, err := c.ListOfflineSnapshot(t.Context(), root, others); err == nil || !strings.Contains(err.Error(), "/cloud/115") {
		t.Fatalf("required mount error masked by ordinary mount, err=%v", err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.listByPathReqs) != 1 || !srv.listByPathReqs[0].ForceRefresh {
		t.Fatalf("unexpected fallback calls: %+v", srv.listByPathReqs)
	}
}

func TestCD2ArticleSnapshotScopedToken(t *testing.T) {
	const scopedRoot = "/115open(19961199)"
	globalMounts := []cd2CloudAPI{
		{Name: "xunlei", UserName: "xl1", Path: "/迅雷下载"},
		{Name: "115open", UserName: "19961199", Path: scopedRoot},
		{Name: "aliyun", UserName: "ali1", Path: "/阿里云盘"},
	}
	notFoundErrs := map[string]error{
		"/98堂":     status.Errorf(codes.NotFound, `find by path: "%s/98堂" not found under "%s"`, scopedRoot, scopedRoot),
		"/迅雷下载":    status.Errorf(codes.NotFound, `find by path: "%s/迅雷下载" not found under "%s"`, scopedRoot, scopedRoot),
		scopedRoot: status.Errorf(codes.NotFound, `find by path: "%s%s" not found under "%s"`, scopedRoot, scopedRoot, scopedRoot),
		"/阿里云盘":    status.Errorf(codes.NotFound, `find by path: "%s/阿里云盘" not found under "%s"`, scopedRoot, scopedRoot),
	}

	t.Run("DetectedViaFindRoot", func(t *testing.T) {
		srv := &mockCD2FullServer{
			cloudAPIs:        globalMounts,
			listAllErrByPath: notFoundErrs,
			listErrors:       notFoundErrs,
			findFiles: map[string]cd2File{
				"/": {
					FullPathName: "/",
					IsDirectory:  true,
					IsRoot:       true,
					IsCloudRoot:  true,
					CloudAPI:     &cd2CloudAPI{Name: "115open", UserName: "19961199", Path: scopedRoot},
				},
			},
			listAllPages: map[string][]cd2OfflineFileListAllResult{
				"115open|19961199": {
					{PageNo: 1, PageCount: 2, OfflineFiles: []cd2OfflineFile{{Name: "Done.mp4", Status: 2, ParentID: scopedRoot + "/98堂"}}},
					{PageNo: 2, PageCount: 2, OfflineFiles: []cd2OfflineFile{{Name: "Busy.mp4", Status: 1, ParentID: "opaque-id"}}},
				},
			},
		}
		c, err := NewCd2Client(startMockCD2FullServer(t, srv), "tok")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		res, err := c.ListOfflineSnapshot(t.Context(), "/98堂", []string{"/下载", "/kurakeep"})
		if err != nil || res.SnapshotPartial || len(res.Tasks) != 2 {
			t.Fatalf("snapshot=%+v err=%v", res, err)
		}
		if res.Tasks[0].SavePath != "/98堂" || res.Tasks[1].SavePath != "/" || res.Tasks[1].StatusText != OfflineStatusRunning {
			t.Fatalf("unexpected tasks: %+v", res.Tasks)
		}
		srv.mu.Lock()
		defer srv.mu.Unlock()
		if len(srv.listAllReqs) != 2 || srv.listAllReqs[0].Path != "/" || srv.listAllReqs[1].Path != "/" {
			t.Fatalf("expected 2 scoped pages at Path=/, got %+v", srv.listAllReqs)
		}
	})

	t.Run("FallbackFromNotFoundUnderRoot", func(t *testing.T) {
		srv := &mockCD2FullServer{
			cloudAPIs:        globalMounts,
			findErr:          status.Error(codes.Unimplemented, "FindFileByPath not implemented"),
			listAllErrByPath: notFoundErrs,
			listErrors:       notFoundErrs,
			listAllPages: map[string][]cd2OfflineFileListAllResult{
				"115open|19961199": {
					{PageNo: 1, PageCount: 1, OfflineFiles: []cd2OfflineFile{{Name: "Article.mp4", Status: 1, ParentID: scopedRoot + "/98堂"}}},
				},
			},
		}
		c, err := NewCd2Client(startMockCD2FullServer(t, srv), "tok")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		res, err := c.ListOfflineSnapshot(t.Context(), "/98堂", []string{"/下载"})
		if err != nil || len(res.Tasks) != 1 || res.Tasks[0].SavePath != "/98堂" || res.Tasks[0].CloudName != "115open" {
			t.Fatalf("fallback snapshot=%+v err=%v", res, err)
		}
		srv.mu.Lock()
		defer srv.mu.Unlock()
		if len(srv.listAllReqs) != 1 || srv.listAllReqs[0].Path != "/" || srv.listAllReqs[0].CloudName != "115open" {
			t.Fatalf("expected fallback ListAllOfflineFiles(Path=/, 115open), got %+v", srv.listAllReqs)
		}
	})
}
