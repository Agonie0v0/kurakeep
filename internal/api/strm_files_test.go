package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/strm"
	"github.com/go-chi/chi/v5"
)

type strmFilesTestHarness struct {
	env    *testEnv
	router http.Handler
}

func newStrmFilesTestHarness(t *testing.T, outputRoot string, enabled bool) *strmFilesTestHarness {
	t.Helper()
	env := setupTestEnv(t, "secret")

	cfg, err := env.db.LoadConfig(t.Context())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.Strm.Enabled = enabled
	cfg.Strm.OutputRoot = outputRoot
	if err := env.db.SaveConfig(t.Context(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	r := chi.NewRouter()
	r.Get("/api/strm/files", env.srv.handleListStrmFiles)
	r.Get("/api/strm/files/content", env.srv.handleReadStrmFileContent)
	r.Put("/api/strm/files/content", env.srv.handleWriteStrmFileContent)
	r.Post("/api/strm/files/rename", env.srv.handleRenameStrmFile)
	r.Post("/api/strm/files/delete", env.srv.handleDeleteStrmFiles)
	r.Post("/api/strm/files/prune-empty", env.srv.handlePruneEmptyStrmDirs)

	return &strmFilesTestHarness{
		env:    env,
		router: r,
	}
}

func (h *strmFilesTestHarness) do(t *testing.T, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reqBody *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		reqBody = bytes.NewReader(raw)
	} else {
		reqBody = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, reqBody)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func mustWriteFile(t *testing.T, fullPath, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", fullPath, err)
	}
	if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", fullPath, err)
	}
}

func mustExist(t *testing.T, fullPath string) {
	t.Helper()
	if _, err := os.Lstat(fullPath); err != nil {
		t.Fatalf("expected %s to exist, err=%v", fullPath, err)
	}
}

func mustNotExist(t *testing.T, fullPath string) {
	t.Helper()
	if _, err := os.Lstat(fullPath); !os.IsNotExist(err) {
		t.Fatalf("expected %s not to exist, err=%v", fullPath, err)
	}
}

func TestStrmFilesMissingOrUnconfiguredOutputRoot(t *testing.T) {
	t.Run("unconfigured", func(t *testing.T) {
		h := newStrmFilesTestHarness(t, "", false)

		rec := h.do(t, http.MethodGet, "/api/strm/files", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("list status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var resp strmFilesListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Enabled || resp.Exists || resp.Writable || resp.OutputRoot != "" || len(resp.Items) != 0 {
			t.Fatalf("unexpected list resp: %+v", resp)
		}

		// Mutations and reads must return 400.
		if c := h.do(t, http.MethodGet, "/api/strm/files/content?path=a.strm", nil).Code; c != http.StatusBadRequest {
			t.Fatalf("read status = %d, want 400", c)
		}
		if c := h.do(t, http.MethodPut, "/api/strm/files/content", map[string]any{"path": "a.strm", "content": "http://x"}).Code; c != http.StatusBadRequest {
			t.Fatalf("write status = %d, want 400", c)
		}
		if c := h.do(t, http.MethodPost, "/api/strm/files/rename", map[string]any{"path": "a.strm", "new_name": "b.strm"}).Code; c != http.StatusBadRequest {
			t.Fatalf("rename status = %d, want 400", c)
		}
		if c := h.do(t, http.MethodPost, "/api/strm/files/delete", map[string]any{"paths": []string{"a.strm"}}).Code; c != http.StatusBadRequest {
			t.Fatalf("delete status = %d, want 400", c)
		}
		if c := h.do(t, http.MethodPost, "/api/strm/files/prune-empty", nil).Code; c != http.StatusBadRequest {
			t.Fatalf("prune status = %d, want 400", c)
		}
	})

	t.Run("nonexistent_dir", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist")
		h := newStrmFilesTestHarness(t, missing, true)

		rec := h.do(t, http.MethodGet, "/api/strm/files", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("list status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var resp strmFilesListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !resp.Enabled || resp.Exists || resp.Writable || resp.OutputRoot == "" || len(resp.Items) != 0 {
			t.Fatalf("unexpected list resp: %+v", resp)
		}

		if c := h.do(t, http.MethodPost, "/api/strm/files/delete", map[string]any{"paths": []string{"a.strm"}}).Code; c != http.StatusBadRequest {
			t.Fatalf("delete status = %d, want 400", c)
		}
		if c := h.do(t, http.MethodPost, "/api/strm/files/prune-empty", nil).Code; c != http.StatusBadRequest {
			t.Fatalf("prune status = %d, want 400", c)
		}
	})
}

func TestStrmFilesListBrowseSortAndStats(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, "cn", "丝足玩家", "10.strm"), "http://example.com/10.mp4\n")
	mustWriteFile(t, filepath.Join(root, "cn", "丝足玩家", "2.strm"), "http://example.com/2.mp4\n")
	mustWriteFile(t, filepath.Join(root, "cn", "丝足玩家", "2.nfo"), "<movie><title>2</title></movie>")
	mustWriteFile(t, filepath.Join(root, "cn", "丝足玩家", "2.zh.srt"), "1\n00:00:01,000 --> 00:00:02,000\nhi\n")
	mustWriteFile(t, filepath.Join(root, "cn", "丝足玩家", "2.ass"), "[Script Info]\n")
	mustWriteFile(t, filepath.Join(root, "cn", "丝足玩家", "2-poster.jpg"), "fakejpg")
	mustWriteFile(t, filepath.Join(root, "cn", "丝足玩家", "notes.txt"), "hello")
	if err := os.MkdirAll(filepath.Join(root, "cn", "丝足玩家", "Extras", "sub1"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(root, "cn", "丝足玩家", "Extras", "clip.strm"), "http://example.com/clip.mp4\n")
	mustWriteFile(t, filepath.Join(root, "jp", "a.strm"), "http://example.com/a.mp4\n")

	h := newStrmFilesTestHarness(t, root, true)

	// Root listing with "/" and empty path should match.
	for _, qPath := range []string{"", "/"} {
		rec := h.do(t, http.MethodGet, "/api/strm/files?path="+url.QueryEscape(qPath), nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("list root(%q) status = %d body=%s", qPath, rec.Code, rec.Body.String())
		}
		var resp strmFilesListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !resp.Enabled || !resp.Exists || !resp.Writable {
			t.Fatalf("expected enabled/exists/writable true, got %+v", resp)
		}
		if resp.CurrentPath != "" || resp.ParentPath != "" || resp.SearchMode || resp.Truncated {
			t.Fatalf("unexpected root metadata: %+v", resp)
		}
		if resp.Stats.DirCount != 2 || len(resp.Items) != 2 {
			t.Fatalf("expected 2 dirs at root, got stats=%+v items=%+v", resp.Stats, resp.Items)
		}
		if resp.Items[0].Name != "cn" || resp.Items[0].ChildCount != 1 || resp.Items[1].Name != "jp" || resp.Items[1].ChildCount != 1 {
			t.Fatalf("unexpected root items: %+v", resp.Items)
		}
	}

	// Subdirectory listing with UTF-8 path.
	rec := h.do(t, http.MethodGet, "/api/strm/files?path="+url.QueryEscape("cn/丝足玩家"), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list subdir status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp strmFilesListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.CurrentPath != "cn/丝足玩家" || resp.ParentPath != "cn" {
		t.Fatalf("unexpected paths: current=%q parent=%q", resp.CurrentPath, resp.ParentPath)
	}
	if resp.Stats.DirCount != 1 || resp.Stats.TotalFiles != 7 || resp.Stats.StrmCount != 2 ||
		resp.Stats.SubtitleCount != 2 || resp.Stats.NfoCount != 1 || resp.Stats.ImageCount != 1 {
		t.Fatalf("unexpected stats: %+v", resp.Stats)
	}

	// First item must be directory "Extras" with child_count=2; "2.strm" must sort before "10.strm".
	if len(resp.Items) != 8 {
		t.Fatalf("expected 8 items, got %d", len(resp.Items))
	}
	if !resp.Items[0].IsDir || resp.Items[0].Name != "Extras" || resp.Items[0].Kind != "dir" || resp.Items[0].ChildCount != 2 {
		t.Fatalf("first item should be Extras dir with child_count=2, got %+v", resp.Items[0])
	}

	idx2 := -1
	idx10 := -1
	kinds := map[string]string{}
	for i, it := range resp.Items {
		kinds[it.Name] = it.Kind
		if it.Name == "2.strm" {
			idx2 = i
		}
		if it.Name == "10.strm" {
			idx10 = i
		}
	}
	if idx2 < 0 || idx10 < 0 || idx2 >= idx10 {
		t.Fatalf("expected natural sort 2.strm (%d) < 10.strm (%d)", idx2, idx10)
	}
	if kinds["2.strm"] != "strm" || kinds["2.zh.srt"] != "subtitle" || kinds["2.ass"] != "subtitle" ||
		kinds["2.nfo"] != "nfo" || kinds["2-poster.jpg"] != "image" || kinds["notes.txt"] != "other" {
		t.Fatalf("unexpected file kinds: %+v", kinds)
	}
}

func TestStrmFilesRecursiveSearchAndTruncation(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, "cn", "ActorAlpha", "ep01.strm"), "http://x/1.mp4\n")
	mustWriteFile(t, filepath.Join(root, "cn", "ActorAlpha", "ep01.nfo"), "<movie/>")
	mustWriteFile(t, filepath.Join(root, "cn", "ActorAlpha", "ep01.zh.srt"), "sub")
	mustWriteFile(t, filepath.Join(root, "jp", "ActorBeta", "SSIS-001.strm"), "http://x/2.mp4\n")
	mustWriteFile(t, filepath.Join(root, "jp", "ActorBeta", "SSIS-001-poster.webp"), "img")

	h := newStrmFilesTestHarness(t, root, true)

	// Search matching relative path (directory name "actoralpha", case-insensitive).
	rec := h.do(t, http.MethodGet, "/api/strm/files?q=actoralpha", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("search status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp strmFilesListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !resp.SearchMode || resp.Truncated || len(resp.Items) != 3 {
		t.Fatalf("expected 3 matched files in search mode, got %+v", resp)
	}
	for _, it := range resp.Items {
		if it.IsDir {
			t.Fatalf("search mode should only return files, got dir %+v", it)
		}
	}

	// Filter by type=strm recursively from root.
	rec = h.do(t, http.MethodGet, "/api/strm/files?type=strm", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("type filter status = %d body=%s", rec.Code, rec.Body.String())
	}
	resp = strmFilesListResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.SearchMode || len(resp.Items) != 2 || resp.Stats.StrmCount != 2 {
		t.Fatalf("expected 2 strm files, got %+v", resp)
	}

	// Invalid type parameter returns 400.
	if c := h.do(t, http.MethodGet, "/api/strm/files?type=bogus", nil).Code; c != http.StatusBadRequest {
		t.Fatalf("invalid type status = %d, want 400", c)
	}

	// Truncation at 1000 items.
	truncRoot := t.TempDir()
	for i := 0; i < 1005; i++ {
		mustWriteFile(t, filepath.Join(truncRoot, fmt.Sprintf("d%02d", i/100), fmt.Sprintf("f%04d.strm", i)), "http://x\n")
	}
	hTrunc := newStrmFilesTestHarness(t, truncRoot, true)
	rec = hTrunc.do(t, http.MethodGet, "/api/strm/files?type=strm", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("trunc search status = %d body=%s", rec.Code, rec.Body.String())
	}
	resp = strmFilesListResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.SearchMode || !resp.Truncated || len(resp.Items) != maxStrmSearchResults {
		t.Fatalf("expected truncated=true and len=%d, got truncated=%v len=%d", maxStrmSearchResults, resp.Truncated, len(resp.Items))
	}
}

func TestStrmFilesReadAndWriteContent(t *testing.T) {
	root := t.TempDir()

	cd2Ref := strm.EncodePlaybackRefCD2("/library/cn/丝足玩家/01.mp4")
	mustWriteFile(t, filepath.Join(root, "cn", "p115.strm"), "http://127.0.0.1:8080/strm/play/115/pc_xyz123/01.mp4?sig=deadbeef\n")
	mustWriteFile(t, filepath.Join(root, "cn", "p115_fid.strm"), "\n  https://media.example.com/strm/play/115/fid%3A998877/movie.mkv?sig=1234\n")
	mustWriteFile(t, filepath.Join(root, "cn", "cd2.strm"), "http://127.0.0.1:8080/strm/play/cd2/"+cd2Ref+"/01.mp4?sig=abcd\n")
	mustWriteFile(t, filepath.Join(root, "cn", "http.strm"), "https://cdn.example.com/v/01.mp4\n")
	mustWriteFile(t, filepath.Join(root, "cn", "local.strm"), "/mnt/cloud/cn/01.mp4\n")
	mustWriteFile(t, filepath.Join(root, "cn", "01.nfo"), "<movie><title>Old</title></movie>")
	mustWriteFile(t, filepath.Join(root, "cn", "01.srt"), "1\n00:00:01,000 --> 00:00:02,000\nold\n")
	mustWriteFile(t, filepath.Join(root, "cn", "01.txt"), "readme text")
	mustWriteFile(t, filepath.Join(root, "cn", "poster.jpg"), "\xFF\xD8\xFF\xD9")
	mustWriteFile(t, filepath.Join(root, "cn", "huge.strm"), strings.Repeat("a", maxStrmTextFileBytes+10))

	h := newStrmFilesTestHarness(t, root, true)

	// 1. Read 115 pick_code kurakeep_302.
	rec := h.do(t, http.MethodGet, "/api/strm/files/content?path=cn/p115.strm", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("read p115.strm status = %d body=%s", rec.Code, rec.Body.String())
	}
	var cr strmFileContentResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &cr)
	if cr.TargetKind != "kurakeep_302" || cr.Backend != config.Backend115 || cr.Ref != "pc_xyz123" || cr.Kind != "strm" {
		t.Fatalf("unexpected p115 parse: %+v", cr)
	}

	// 2. Read 115 fid: kurakeep_302 with leading blank line.
	rec = h.do(t, http.MethodGet, "/api/strm/files/content?path=cn/p115_fid.strm", nil)
	cr = strmFileContentResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &cr)
	if cr.TargetKind != "kurakeep_302" || cr.Backend != "115" || cr.Ref != "fid:998877" {
		t.Fatalf("unexpected p115_fid parse: %+v", cr)
	}

	// 3. Read cd2 kurakeep_302 decodes base64url ref to cloud_path.
	rec = h.do(t, http.MethodGet, "/api/strm/files/content?path=cn/cd2.strm", nil)
	cr = strmFileContentResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &cr)
	if cr.TargetKind != "kurakeep_302" || cr.Backend != config.BackendCD2 || cr.Ref != "/library/cn/丝足玩家/01.mp4" {
		t.Fatalf("unexpected cd2 parse: %+v", cr)
	}

	// 4. Read http_url and local_path.
	rec = h.do(t, http.MethodGet, "/api/strm/files/content?path=cn/http.strm", nil)
	cr = strmFileContentResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &cr)
	if cr.TargetKind != "http_url" || cr.Target != "https://cdn.example.com/v/01.mp4" {
		t.Fatalf("unexpected http parse: %+v", cr)
	}

	rec = h.do(t, http.MethodGet, "/api/strm/files/content?path=cn/local.strm", nil)
	cr = strmFileContentResponse{}
	_ = json.Unmarshal(rec.Body.Bytes(), &cr)
	if cr.TargetKind != "local_path" || cr.Target != "/mnt/cloud/cn/01.mp4" {
		t.Fatalf("unexpected local parse: %+v", cr)
	}

	// 5. Reject reading dir, image, huge file, missing file.
	if c := h.do(t, http.MethodGet, "/api/strm/files/content?path=cn", nil).Code; c != http.StatusBadRequest {
		t.Fatalf("read dir status = %d, want 400", c)
	}
	if c := h.do(t, http.MethodGet, "/api/strm/files/content?path=cn/poster.jpg", nil).Code; c != http.StatusBadRequest {
		t.Fatalf("read jpg status = %d, want 400", c)
	}
	if c := h.do(t, http.MethodGet, "/api/strm/files/content?path=cn/huge.strm", nil).Code; c != http.StatusBadRequest {
		t.Fatalf("read huge status = %d, want 400", c)
	}
	if c := h.do(t, http.MethodGet, "/api/strm/files/content?path=cn/missing.strm", nil).Code; c != http.StatusNotFound {
		t.Fatalf("read missing status = %d, want 404", c)
	}

	// 6. Write existing .strm atomically.
	newURL := "https://new-cdn.example.com/video.mp4\n"
	rec = h.do(t, http.MethodPut, "/api/strm/files/content", map[string]any{
		"path":    "cn/http.strm",
		"content": newURL,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("write strm status = %d body=%s", rec.Code, rec.Body.String())
	}
	var wr strmFileWriteResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &wr)
	if !wr.OK || wr.RelPath != "cn/http.strm" || wr.Target != "https://new-cdn.example.com/video.mp4" || wr.TargetKind != "http_url" {
		t.Fatalf("unexpected write resp: %+v", wr)
	}
	diskBytes, err := os.ReadFile(filepath.Join(root, "cn", "http.strm"))
	if err != nil || string(diskBytes) != newURL {
		t.Fatalf("disk content = %q err=%v, want %q", string(diskBytes), err, newURL)
	}

	// 7. Write existing .nfo and .srt.
	if c := h.do(t, http.MethodPut, "/api/strm/files/content", map[string]any{
		"path":    "cn/01.nfo",
		"content": "<movie><title>New</title></movie>",
	}).Code; c != http.StatusOK {
		t.Fatalf("write nfo status = %d, want 200", c)
	}
	if c := h.do(t, http.MethodPut, "/api/strm/files/content", map[string]any{
		"path":    "cn/01.srt",
		"content": "1\n00:00:01,000 --> 00:00:03,000\nnew\n",
	}).Code; c != http.StatusOK {
		t.Fatalf("write srt status = %d, want 200", c)
	}

	// 8. Reject empty .strm, non-writable ext (.txt, .jpg), nonexistent, >2MB.
	if c := h.do(t, http.MethodPut, "/api/strm/files/content", map[string]any{
		"path":    "cn/http.strm",
		"content": "   \n\t ",
	}).Code; c != http.StatusBadRequest {
		t.Fatalf("write empty strm status = %d, want 400", c)
	}
	if c := h.do(t, http.MethodPut, "/api/strm/files/content", map[string]any{
		"path":    "cn/01.txt",
		"content": "updated",
	}).Code; c != http.StatusBadRequest {
		t.Fatalf("write txt status = %d, want 400", c)
	}
	if c := h.do(t, http.MethodPut, "/api/strm/files/content", map[string]any{
		"path":    "cn/new_file.strm",
		"content": "http://example.com/a.mp4",
	}).Code; c != http.StatusNotFound {
		t.Fatalf("write nonexistent status = %d, want 404", c)
	}
	if c := h.do(t, http.MethodPut, "/api/strm/files/content", map[string]any{
		"path":    "cn/http.strm",
		"content": strings.Repeat("x", maxStrmTextFileBytes+1),
	}).Code; c != http.StatusBadRequest {
		t.Fatalf("write huge status = %d, want 400", c)
	}
}

func TestStrmFilesRenameWithCompanions(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "cn", "pack")
	mustWriteFile(t, filepath.Join(dir, "ep01.strm"), "http://x/1.mp4\n")
	mustWriteFile(t, filepath.Join(dir, "ep01.nfo"), "<movie/>")
	mustWriteFile(t, filepath.Join(dir, "ep01-poster.jpg"), "poster")
	mustWriteFile(t, filepath.Join(dir, "ep01-fanart.png"), "fanart")
	mustWriteFile(t, filepath.Join(dir, "ep01-thumb.webp"), "thumb")
	mustWriteFile(t, filepath.Join(dir, "ep01.zh.srt"), "srt")
	mustWriteFile(t, filepath.Join(dir, "ep01.chs.ass"), "ass")
	mustWriteFile(t, filepath.Join(dir, "ep01.en.vtt"), "vtt")
	mustWriteFile(t, filepath.Join(dir, "ep01.sub"), "sub")
	mustWriteFile(t, filepath.Join(dir, "ep01.idx"), "idx")
	// Prefix-colliding and unrelated files that MUST NOT be renamed.
	mustWriteFile(t, filepath.Join(dir, "ep010.srt"), "other ep")
	mustWriteFile(t, filepath.Join(dir, "other.nfo"), "unrelated")

	h := newStrmFilesTestHarness(t, root, true)

	rec := h.do(t, http.MethodPost, "/api/strm/files/rename", map[string]any{
		"path":              "cn/pack/ep01.strm",
		"new_name":          "movie01.strm",
		"rename_companions": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("rename status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp strmFileRenameResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || resp.OldPath != "cn/pack/ep01.strm" || resp.NewPath != "cn/pack/movie01.strm" {
		t.Fatalf("unexpected rename resp: %+v", resp)
	}
	if len(resp.RenamedCompanions) != 9 {
		t.Fatalf("expected 9 renamed companions, got %d: %v", len(resp.RenamedCompanions), resp.RenamedCompanions)
	}

	mustExist(t, filepath.Join(dir, "movie01.strm"))
	mustExist(t, filepath.Join(dir, "movie01.nfo"))
	mustExist(t, filepath.Join(dir, "movie01-poster.jpg"))
	mustExist(t, filepath.Join(dir, "movie01-fanart.png"))
	mustExist(t, filepath.Join(dir, "movie01-thumb.webp"))
	mustExist(t, filepath.Join(dir, "movie01.zh.srt"))
	mustExist(t, filepath.Join(dir, "movie01.chs.ass"))
	mustExist(t, filepath.Join(dir, "movie01.en.vtt"))
	mustExist(t, filepath.Join(dir, "movie01.sub"))
	mustExist(t, filepath.Join(dir, "movie01.idx"))
	mustNotExist(t, filepath.Join(dir, "ep01.strm"))
	mustNotExist(t, filepath.Join(dir, "ep01.nfo"))

	// Untouched sibling files.
	mustExist(t, filepath.Join(dir, "ep010.srt"))
	mustExist(t, filepath.Join(dir, "other.nfo"))

	// Conflict with existing item returns 409.
	if c := h.do(t, http.MethodPost, "/api/strm/files/rename", map[string]any{
		"path":     "cn/pack/movie01.nfo",
		"new_name": "other.nfo",
	}).Code; c != http.StatusConflict {
		t.Fatalf("rename conflict status = %d, want 409", c)
	}

	// Invalid new_name values return 400.
	for _, badName := range []string{"", ".", "..", "a..b.strm", "a/b.strm", `a\b.strm`, "a\x00b.strm"} {
		if c := h.do(t, http.MethodPost, "/api/strm/files/rename", map[string]any{
			"path":     "cn/pack/movie01.strm",
			"new_name": badName,
		}).Code; c != http.StatusBadRequest {
			t.Fatalf("bad new_name %q status = %d, want 400", badName, c)
		}
	}
}

func TestStrmFilesDeleteWithCompanionsAndPrune(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, "cn", "actor", "ep01.strm"), "http://x/1.mp4\n")
	mustWriteFile(t, filepath.Join(root, "cn", "actor", "ep01.nfo"), "<movie/>")
	mustWriteFile(t, filepath.Join(root, "cn", "actor", "ep01-poster.jpg"), "jpg")
	mustWriteFile(t, filepath.Join(root, "cn", "actor", "ep01.zh.srt"), "srt")
	mustWriteFile(t, filepath.Join(root, "keep", "stay.strm"), "http://x/stay.mp4\n")
	mustWriteFile(t, filepath.Join(root, "rmdir", "nested", "a.strm"), "http://x/a.mp4\n")

	h := newStrmFilesTestHarness(t, root, true)

	// Atomic pre-validation: one bad path aborts entire delete batch without touching keep/stay.strm.
	if c := h.do(t, http.MethodPost, "/api/strm/files/delete", map[string]any{
		"paths": []string{"keep/stay.strm", "../escape.strm"},
	}).Code; c != http.StatusBadRequest {
		t.Fatalf("batch with bad path status = %d, want 400", c)
	}
	mustExist(t, filepath.Join(root, "keep", "stay.strm"))

	// Delete .strm with delete_companions=true and prune_empty_dirs=true.
	rec := h.do(t, http.MethodPost, "/api/strm/files/delete", map[string]any{
		"paths":             []string{"cn/actor/ep01.strm"},
		"delete_companions": true,
		"prune_empty_dirs":  true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp strmFilesDeleteResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || resp.DeletedCount != 4 || resp.CompanionDeleted != 3 {
		t.Fatalf("unexpected delete resp: %+v", resp)
	}
	if !slices.Contains(resp.PrunedDirs, "cn/actor") || !slices.Contains(resp.PrunedDirs, "cn") {
		t.Fatalf("expected cn/actor and cn pruned, got %v", resp.PrunedDirs)
	}
	mustNotExist(t, filepath.Join(root, "cn"))
	mustExist(t, root) // OutputRoot MUST NEVER be deleted.
	mustExist(t, filepath.Join(root, "keep", "stay.strm"))

	// Delete an entire subdirectory recursively.
	rec = h.do(t, http.MethodPost, "/api/strm/files/delete", map[string]any{
		"paths": []string{"rmdir"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("delete dir status = %d body=%s", rec.Code, rec.Body.String())
	}
	mustNotExist(t, filepath.Join(root, "rmdir"))
	mustExist(t, root)
}

func TestStrmFilesPruneEmptyDirs(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "emptyA", "emptyB", "emptyC"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "keep", "emptyLeaf"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(root, "keep", "video.strm"), "http://x/v.mp4\n")

	h := newStrmFilesTestHarness(t, root, true)

	rec := h.do(t, http.MethodPost, "/api/strm/files/prune-empty", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("prune status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp strmPruneEmptyDirsResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || resp.PrunedCount != 4 {
		t.Fatalf("expected 4 pruned dirs, got %+v", resp)
	}
	mustNotExist(t, filepath.Join(root, "emptyA"))
	mustNotExist(t, filepath.Join(root, "keep", "emptyLeaf"))
	mustExist(t, filepath.Join(root, "keep", "video.strm"))
	mustExist(t, root)

	// Even when OutputRoot becomes completely empty, OutputRoot itself is never removed.
	_ = os.RemoveAll(filepath.Join(root, "keep"))
	if err := os.MkdirAll(filepath.Join(root, "only_empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec = h.do(t, http.MethodPost, "/api/strm/files/prune-empty", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("prune empty root status = %d body=%s", rec.Code, rec.Body.String())
	}
	mustNotExist(t, filepath.Join(root, "only_empty"))
	mustExist(t, root)
}

func TestStrmFilesSecurityBoundaries(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "strm_root")
	outside := filepath.Join(parent, "outside_secret")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(root, "ok.strm"), "http://example.com/ok.mp4\n")
	mustWriteFile(t, filepath.Join(outside, "secret.strm"), "http://secret.internal/private.mp4\n")

	h := newStrmFilesTestHarness(t, root, true)

	// 1. Path traversal, NUL byte, and absolute paths rejected with 400 everywhere.
	t.Run("path_traversal_nul_and_absolute", func(t *testing.T) {
		badPaths := []string{
			"../outside_secret/secret.strm",
			`..\outside_secret\secret.strm`,
			"sub/../../outside_secret/secret.strm",
			"/etc/passwd",
			`C:\Windows\win.ini`,
			"ok\x00.strm",
		}
		for _, bp := range badPaths {
			if c := h.do(t, http.MethodGet, "/api/strm/files?path="+url.QueryEscape(bp), nil).Code; c != http.StatusBadRequest {
				t.Fatalf("list bad path %q status = %d, want 400", bp, c)
			}
			if c := h.do(t, http.MethodGet, "/api/strm/files/content?path="+url.QueryEscape(bp), nil).Code; c != http.StatusBadRequest {
				t.Fatalf("read bad path %q status = %d, want 400", bp, c)
			}
			if c := h.do(t, http.MethodPut, "/api/strm/files/content", map[string]any{"path": bp, "content": "http://x"}).Code; c != http.StatusBadRequest {
				t.Fatalf("write bad path %q status = %d, want 400", bp, c)
			}
			if c := h.do(t, http.MethodPost, "/api/strm/files/rename", map[string]any{"path": bp, "new_name": "renamed.strm"}).Code; c != http.StatusBadRequest {
				t.Fatalf("rename bad path %q status = %d, want 400", bp, c)
			}
			if c := h.do(t, http.MethodPost, "/api/strm/files/delete", map[string]any{"paths": []string{bp}}).Code; c != http.StatusBadRequest {
				t.Fatalf("delete bad path %q status = %d, want 400", bp, c)
			}
		}
	})

	// 2. Deleting, renaming, writing, or reading OutputRoot itself is strictly forbidden (400).
	t.Run("root_protection", func(t *testing.T) {
		for _, rootRef := range []string{"", "/", "."} {
			if c := h.do(t, http.MethodGet, "/api/strm/files/content?path="+url.QueryEscape(rootRef), nil).Code; c != http.StatusBadRequest {
				t.Fatalf("read root %q status = %d, want 400", rootRef, c)
			}
			if c := h.do(t, http.MethodPut, "/api/strm/files/content", map[string]any{"path": rootRef, "content": "http://x"}).Code; c != http.StatusBadRequest {
				t.Fatalf("write root %q status = %d, want 400", rootRef, c)
			}
			if c := h.do(t, http.MethodPost, "/api/strm/files/rename", map[string]any{"path": rootRef, "new_name": "hacked"}).Code; c != http.StatusBadRequest {
				t.Fatalf("rename root %q status = %d, want 400", rootRef, c)
			}
			if c := h.do(t, http.MethodPost, "/api/strm/files/delete", map[string]any{"paths": []string{rootRef}}).Code; c != http.StatusBadRequest {
				t.Fatalf("delete root %q status = %d, want 400", rootRef, c)
			}
		}
		mustExist(t, root)
	})

	// 3. Symlink / NTFS junction escape tests.
	t.Run("symlink_escape", func(t *testing.T) {
		createDirLink := func(target, link string) error {
			if err := os.Symlink(target, link); err == nil {
				return nil
			} else if runtime.GOOS != "windows" {
				return err
			}
			// On Windows without SeCreateSymbolicLinkPrivilege, NTFS directory junctions
			// work unprivileged and exercise the exact same reparse-point / EvalSymlinks guard.
			cmd := exec.Command("cmd", "/c", "mklink", "/J", link, target)
			if out, jErr := cmd.CombinedOutput(); jErr != nil {
				return fmt.Errorf("mklink /J failed: %v (%s)", jErr, strings.TrimSpace(string(out)))
			}
			return nil
		}

		escapeDirLink := filepath.Join(root, "escape_dir")
		if err := createDirLink(outside, escapeDirLink); err != nil {
			t.Skipf("dir symlink/junction unavailable: %v", err)
		}
		selfRootLink := filepath.Join(root, "self_root")
		if err := createDirLink(root, selfRootLink); err != nil {
			t.Fatalf("create self-root link: %v", err)
		}

		symPaths := []string{"escape_dir", "escape_dir/secret.strm"}
		escapeFileLink := filepath.Join(root, "escape.strm")
		if err := os.Symlink(filepath.Join(outside, "secret.strm"), escapeFileLink); err == nil {
			symPaths = append(symPaths, "escape.strm")
		}

		// Escaping links must be rejected with 400 across all operations.
		for _, symPath := range symPaths {
			if c := h.do(t, http.MethodGet, "/api/strm/files?path="+url.QueryEscape(symPath), nil).Code; c != http.StatusBadRequest {
				t.Fatalf("list symlink %q status = %d, want 400", symPath, c)
			}
			if c := h.do(t, http.MethodGet, "/api/strm/files/content?path="+url.QueryEscape(symPath), nil).Code; c != http.StatusBadRequest {
				t.Fatalf("read symlink %q status = %d, want 400", symPath, c)
			}
			if c := h.do(t, http.MethodPut, "/api/strm/files/content", map[string]any{"path": symPath, "content": "http://evil"}).Code; c != http.StatusBadRequest {
				t.Fatalf("write symlink %q status = %d, want 400", symPath, c)
			}
			if c := h.do(t, http.MethodPost, "/api/strm/files/rename", map[string]any{"path": symPath, "new_name": "pwn.strm"}).Code; c != http.StatusBadRequest {
				t.Fatalf("rename symlink %q status = %d, want 400", symPath, c)
			}
			if c := h.do(t, http.MethodPost, "/api/strm/files/delete", map[string]any{"paths": []string{symPath}}).Code; c != http.StatusBadRequest {
				t.Fatalf("delete symlink %q status = %d, want 400", symPath, c)
			}
		}

		// Self-root link must not allow deleting or renaming OutputRoot.
		if c := h.do(t, http.MethodPost, "/api/strm/files/delete", map[string]any{"paths": []string{"self_root"}}).Code; c != http.StatusBadRequest {
			t.Fatalf("delete self_root symlink status = %d, want 400", c)
		}
		if c := h.do(t, http.MethodPost, "/api/strm/files/rename", map[string]any{"path": "self_root", "new_name": "moved_root"}).Code; c != http.StatusBadRequest {
			t.Fatalf("rename self_root symlink status = %d, want 400", c)
		}

		// Root listing & recursive search must hide escaping links.
		rec := h.do(t, http.MethodGet, "/api/strm/files", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("list root with symlinks status = %d body=%s", rec.Code, rec.Body.String())
		}
		var listResp strmFilesListResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
		for _, it := range listResp.Items {
			if it.Name == "escape_dir" || it.Name == "escape.strm" {
				t.Fatalf("escaping symlink leaked into listing: %+v", it)
			}
		}

		rec = h.do(t, http.MethodGet, "/api/strm/files?q=secret", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("search with symlinks status = %d body=%s", rec.Code, rec.Body.String())
		}
		listResp = strmFilesListResponse{}
		_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
		if len(listResp.Items) != 0 {
			t.Fatalf("escaping symlink leaked into recursive search: %+v", listResp.Items)
		}

		// Verify outside secret file was completely untouched.
		rawSecret, err := os.ReadFile(filepath.Join(outside, "secret.strm"))
		if err != nil || string(rawSecret) != "http://secret.internal/private.mp4\n" {
			t.Fatalf("outside secret modified or missing: %q err=%v", string(rawSecret), err)
		}
	})
}
