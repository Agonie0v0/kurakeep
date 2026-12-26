package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func setupFolderManageTestEnv(t *testing.T, storageFactory func(config.AppConfig) (storage.Client, error)) *testEnv {
	t.Helper()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	eng := engine.New(database, engine.NewHub(),
		engine.WithStorageFactory(storageFactory),
		engine.WithOpDelayOverride(0, 0),
	)
	srv, err := NewServer(database, eng, WithInitialPassword("secret"))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Close)

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	env := &testEnv{
		db:     database,
		srv:    srv,
		httpTS: ts,
		client: &http.Client{Jar: jar, Timeout: 10 * time.Second},
	}
	env.login(t, "secret")
	return env
}

type failingDeleteStorage struct {
	storage.Client
	resolveErr error
	deleteErr  error
}

func (f *failingDeleteStorage) ResolveDir(ctx context.Context, ref string) (string, error) {
	if f.resolveErr != nil {
		return "", f.resolveErr
	}
	return f.Client.ResolveDir(ctx, ref)
}

func (f *failingDeleteStorage) Delete(ctx context.Context, ids []string, pacer *storage.Pacer, what string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	return f.Client.Delete(ctx, ids, pacer, what)
}

func TestMediaFolderItemIDs(t *testing.T) {
	env := setupTestEnv(t, "secret")
	env.login(t, "secret")
	ctx := context.Background()

	// Seed nested folder items across multiple depths + sibling prefix collision + different category & root.
	seed := []*db.MediaItem{
		{ItemKey: "fid:tims:direct", RootID: 1, CategoryID: "cn", Title: "Tims-直属", TargetDir: "/115open/kurakeep/media/国产/91Tims原版福利"},
		{ItemKey: "fid:tims:288:1", RootID: 1, CategoryID: "cn", Title: "Tims-288-1", TargetDir: "/115open/kurakeep/media/国产/91Tims原版福利/288VIP"},
		{ItemKey: "fid:tims:288:2", RootID: 2, CategoryID: "cn", Title: "Tims-288-2", TargetDir: "/115open/kurakeep/media/国产/91Tims原版福利/288VIP/"},
		{ItemKey: "fid:tims:deep", RootID: 1, CategoryID: "jav", Title: "Tims-深层日区", TargetDir: "/115open/kurakeep/media/国产/91Tims原版福利/288VIP/特典"},
		{ItemKey: "fid:sibling:1", RootID: 1, CategoryID: "cn", Title: "兄弟目录-1", TargetDir: "/115open/kurakeep/media/国产/91Tims原版福利2"},
		{ItemKey: "fid:sibling:2", RootID: 1, CategoryID: "cn", Title: "兄弟子目录-2", TargetDir: "/115open/kurakeep/media/国产/91Tims原版福利2/288VIP"},
	}
	for _, it := range seed {
		if err := env.db.UpsertMediaItem(ctx, it); err != nil {
			t.Fatalf("upsert %s: %v", it.ItemKey, err)
		}
	}

	// Add 25 more items under another subfolder to confirm no pagination cap (e.g. >20 items returned at once).
	wantAllIDs := []int64{seed[0].ID, seed[1].ID, seed[2].ID, seed[3].ID}
	wantCNIDs := []int64{seed[0].ID, seed[1].ID, seed[2].ID}
	wantRoot1IDs := []int64{seed[0].ID, seed[1].ID, seed[3].ID}
	for i := 1; i <= 25; i++ {
		it := &db.MediaItem{
			ItemKey:    fmt.Sprintf("fid:tims:bulk:%d", i),
			RootID:     1,
			CategoryID: "cn",
			Title:      fmt.Sprintf("Bulk-%02d", i),
			TargetDir:  "/115open/kurakeep/media/国产/91Tims原版福利/合集B",
		}
		if err := env.db.UpsertMediaItem(ctx, it); err != nil {
			t.Fatalf("upsert bulk %d: %v", i, err)
		}
		wantAllIDs = append(wantAllIDs, it.ID)
		wantCNIDs = append(wantCNIDs, it.ID)
		wantRoot1IDs = append(wantRoot1IDs, it.ID)
	}
	slices.Sort(wantAllIDs)
	slices.Sort(wantCNIDs)
	slices.Sort(wantRoot1IDs)

	type itemIDsResp struct {
		Folder  string  `json:"folder"`
		ItemIDs []int64 `json:"item_ids"`
		Total   int     `json:"total"`
	}

	// 1. All nested items under 91Tims原版福利, strictly excluding 91Tims原版福利2.
	q := url.Values{}
	q.Set("folder", "/115open/kurakeep/media/国产/91Tims原版福利/")
	resp, raw := env.doJSON(t, http.MethodGet, "/api/media/folders/item-ids?"+q.Encode(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET item-ids status=%d body=%s", resp.StatusCode, raw)
	}
	var got itemIDsResp
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Folder != "/115open/kurakeep/media/国产/91Tims原版福利" {
		t.Fatalf("unexpected normalized folder: %q", got.Folder)
	}
	if got.Total != len(wantAllIDs) || !slices.Equal(got.ItemIDs, wantAllIDs) {
		t.Fatalf("unexpected item_ids: total=%d got=%v want=%v", got.Total, got.ItemIDs, wantAllIDs)
	}
	if slices.Contains(got.ItemIDs, seed[4].ID) || slices.Contains(got.ItemIDs, seed[5].ID) {
		t.Fatalf("must not include sibling folder items: %v", got.ItemIDs)
	}

	// 2. Filter by category_id=cn.
	qCat := url.Values{}
	qCat.Set("folder", "/115open/kurakeep/media/国产/91Tims原版福利")
	qCat.Set("category_id", "cn")
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/folders/item-ids?"+qCat.Encode(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("category filtered status=%d body=%s", resp.StatusCode, raw)
	}
	var gotCN itemIDsResp
	_ = json.Unmarshal(raw, &gotCN)
	if gotCN.Total != len(wantCNIDs) || !slices.Equal(gotCN.ItemIDs, wantCNIDs) {
		t.Fatalf("unexpected cn filtered item_ids: total=%d got=%v want=%v", gotCN.Total, gotCN.ItemIDs, wantCNIDs)
	}

	// 3. Filter by root_id=1.
	qRoot := url.Values{}
	qRoot.Set("folder", "/115open/kurakeep/media/国产/91Tims原版福利")
	qRoot.Set("root_id", "1")
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/folders/item-ids?"+qRoot.Encode(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("root_id filtered status=%d body=%s", resp.StatusCode, raw)
	}
	var gotR1 itemIDsResp
	_ = json.Unmarshal(raw, &gotR1)
	if gotR1.Total != len(wantRoot1IDs) || !slices.Equal(gotR1.ItemIDs, wantRoot1IDs) {
		t.Fatalf("unexpected root_id=1 filtered item_ids: total=%d got=%v want=%v", gotR1.Total, gotR1.ItemIDs, wantRoot1IDs)
	}

	// 4. Empty folder result serializes item_ids as [] (never null).
	qEmpty := url.Values{}
	qEmpty.Set("folder", "/115open/kurakeep/media/国产/不存在的文件夹")
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/folders/item-ids?"+qEmpty.Encode(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty folder status=%d body=%s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), `"item_ids":null`) || !strings.Contains(string(raw), `"item_ids":[]`) {
		t.Fatalf("expected non-null empty item_ids array, got %s", raw)
	}

	// 5. Validation errors -> 400 Bad Request.
	for _, tc := range []struct {
		name  string
		query string
	}{
		{"missing_folder", ""},
		{"blank_folder", "folder=%20%20"},
		{"root_slash", "folder=/"},
		{"traversal_dotdot", "folder=/115/国产/../日区"},
		{"invalid_root_id", "folder=/115/国产/A&root_id=-5"},
	} {
		resp, raw = env.doJSON(t, http.MethodGet, "/api/media/folders/item-ids?"+tc.query, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status=%d want 400 body=%s", tc.name, resp.StatusCode, raw)
		}
	}
}

func TestMediaFolderPurgeGuardrailsAndErrorHandling(t *testing.T) {
	ctx := context.Background()
	localRoot := t.TempDir()
	strmRoot := t.TempDir()

	var (
		mu       sync.Mutex
		failNext error
	)
	localCli, err := storage.NewLocalClient(localRoot)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	env := setupFolderManageTestEnv(t, func(cfg config.AppConfig) (storage.Client, error) {
		mu.Lock()
		delErr := failNext
		mu.Unlock()
		if delErr != nil {
			return &failingDeleteStorage{Client: localCli, deleteErr: delErr}, nil
		}
		return localCli, nil
	})

	cfg, err := env.db.LoadConfig(ctx)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = localRoot
	cfg.CnLibrary = "/国产"
	cfg.JavLibrary = "/日区"
	cfg.Categories = []config.CategoryConfig{
		{ID: "cn", Name: "国产", Enabled: true, Pipeline: config.PipelineClean, Scraper: config.ScraperNone, LibraryDir: "/国产"},
		{ID: "jav", Name: "日区", Enabled: true, Pipeline: config.PipelineScrape, Scraper: config.ScraperBuiltin, LibraryDir: "/日区"},
	}
	cfg.Strm.Enabled = true
	cfg.Strm.OutputRoot = strmRoot
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	cfg.Normalize()
	if err := env.db.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	// Create real source + STRM files under /国产/合集A.
	workAbs := filepath.Join(localRoot, "国产", "合集A")
	if err := os.MkdirAll(workAbs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workAbs, "a.mp4"), []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	strmWorkAbs := filepath.Join(strmRoot, "国产", "合集A")
	if err := os.MkdirAll(strmWorkAbs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(strmWorkAbs, "a.strm"), []byte("strm"), 0o644); err != nil {
		t.Fatal(err)
	}

	itemA := &db.MediaItem{
		ItemKey:      "guard:a",
		CategoryID:   "cn",
		Title:        "合集A-1",
		TargetDir:    "/国产/合集A",
		StorageScope: localCli.StorageInstanceID(),
	}
	if err := env.db.UpsertMediaItem(ctx, itemA); err != nil {
		t.Fatal(err)
	}

	// 1. Missing confirm=true -> 400.
	resp, raw := env.doJSON(t, http.MethodPost, "/api/media/folders/purge", map[string]any{
		"folder":  "/国产/合集A",
		"confirm": false,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("confirm=false status=%d want 400 body=%s", resp.StatusCode, raw)
	}

	// 2. Empty or root "/" -> 400.
	for _, bad := range []string{"", "   ", "/"} {
		resp, raw = env.doJSON(t, http.MethodPost, "/api/media/folders/purge", map[string]any{
			"folder":  bad,
			"confirm": true,
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("folder=%q status=%d want 400 body=%s", bad, resp.StatusCode, raw)
		}
	}

	// 3. Protected category root / traversal / recycle bin blocked with 409 regardless of delete_source_files.
	for _, delSrc := range []bool{true, false} {
		for _, protected := range []string{
			"/国产",
			"/国产/",
			"/国产/../日区",
			"/国产/.kurakeep_recycle/sub",
		} {
			resp, raw = env.doJSON(t, http.MethodPost, "/api/media/folders/purge", map[string]any{
				"folder":              protected,
				"confirm":             true,
				"delete_source_files": delSrc,
				"delete_local_strm":   true,
				"notify_emby":         false,
			})
			if resp.StatusCode != http.StatusConflict {
				t.Fatalf("protected=%q delSrc=%v status=%d want 409 body=%s", protected, delSrc, resp.StatusCode, raw)
			}
		}
	}
	// Verify nothing touched after 409s.
	if _, err := os.Stat(filepath.Join(workAbs, "a.mp4")); err != nil {
		t.Fatalf("source file must remain intact after 409: %v", err)
	}
	if _, err := os.Stat(filepath.Join(strmWorkAbs, "a.strm")); err != nil {
		t.Fatalf("strm file must remain intact after 409: %v", err)
	}
	if _, err := env.db.GetMediaItem(ctx, itemA.ID); err != nil {
		t.Fatalf("DB item must remain intact after 409: %v", err)
	}

	// 4. Storage scope mismatch -> 409 Conflict without touching source or DB.
	mismatchItem := &db.MediaItem{
		ItemKey:      "guard:mismatch",
		CategoryID:   "cn",
		Title:        "跨存储合集",
		TargetDir:    "/国产/跨存储合集",
		StorageScope: "cd2:10.0.0.99:19798",
	}
	if err := env.db.UpsertMediaItem(ctx, mismatchItem); err != nil {
		t.Fatal(err)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/media/folders/purge", map[string]any{
		"folder":              "/国产/跨存储合集",
		"confirm":             true,
		"delete_source_files": true,
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("storage mismatch status=%d want 409 body=%s", resp.StatusCode, raw)
	}
	if _, err := env.db.GetMediaItem(ctx, mismatchItem.ID); err != nil {
		t.Fatalf("mismatch item must not be deleted on 409: %v", err)
	}

	// 5. Real storage deletion error (permission/network) -> 502 and MUST NOT silently delete DB index!
	mu.Lock()
	failNext = errors.New("permission denied on remote storage")
	mu.Unlock()
	resp, raw = env.doJSON(t, http.MethodPost, "/api/media/folders/purge", map[string]any{
		"folder":              "/国产/合集A",
		"confirm":             true,
		"delete_source_files": true,
	})
	mu.Lock()
	failNext = nil
	mu.Unlock()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("storage permission error status=%d want 502 body=%s", resp.StatusCode, raw)
	}
	if _, err := env.db.GetMediaItem(ctx, itemA.ID); err != nil {
		t.Fatalf("DB item must NOT be silently deleted when source delete fails: %v", err)
	}

	// 6. Source dir already missing on storage (os.ErrNotExist) -> warning recorded, stale index cleaned!
	ghostItem := &db.MediaItem{
		ItemKey:      "guard:ghost",
		CategoryID:   "cn",
		Title:        "已手动删掉的目录",
		TargetDir:    "/国产/不存在的旧目录",
		StorageScope: localCli.StorageInstanceID(),
	}
	if err := env.db.UpsertMediaItem(ctx, ghostItem); err != nil {
		t.Fatal(err)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/media/folders/purge", map[string]any{
		"folder":              "/国产/不存在的旧目录",
		"confirm":             true,
		"delete_source_files": true,
		"delete_local_strm":   true,
		"notify_emby":         false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("missing source dir status=%d want 200 body=%s", resp.StatusCode, raw)
	}
	m := decodeMap(t, raw)
	if m["source_deleted"] != false || m["removed_items"].(float64) != 1 {
		t.Fatalf("unexpected ghost cleanup response: %s", raw)
	}
	warns, _ := m["warnings"].([]any)
	if len(warns) == 0 {
		t.Fatalf("expected warning when source dir already absent, got %s", raw)
	}
	if _, err := env.db.GetMediaItem(ctx, ghostItem.ID); err == nil {
		t.Fatalf("expected ghost DB item cleaned")
	}
}

func TestMediaFolderPurgeIndexOnlyMode(t *testing.T) {
	ctx := context.Background()
	localRoot := t.TempDir()
	strmRoot := t.TempDir()

	var embyCalls int
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		embyCalls++
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(embySrv.Close)

	localCli, err := storage.NewLocalClient(localRoot)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	env := setupFolderManageTestEnv(t, func(cfg config.AppConfig) (storage.Client, error) {
		return localCli, nil
	})

	cfg, _ := env.db.LoadConfig(ctx)
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = localRoot
	cfg.CnLibrary = "/国产"
	cfg.Categories = []config.CategoryConfig{
		{ID: "cn", Name: "国产", Enabled: true, Pipeline: config.PipelineClean, Scraper: config.ScraperNone, LibraryDir: "/国产"},
	}
	cfg.Strm.Enabled = true
	cfg.Strm.OutputRoot = strmRoot
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	cfg.Emby.Enabled = true
	cfg.Emby.BaseURL = embySrv.URL
	cfg.Emby.APIKey = "test-emby-key"
	cfg.Normalize()
	if err := env.db.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	// Create target folder + subfolder + sibling folder on disk and in STRM.
	for _, rel := range []string{
		filepath.Join("国产", "91Tims原版福利", "direct.mp4"),
		filepath.Join("国产", "91Tims原版福利", "288VIP", "vip1.mp4"),
		filepath.Join("国产", "91Tims原版福利2", "keep.mp4"),
	} {
		full := filepath.Join(localRoot, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("vid"), 0o644); err != nil {
			t.Fatal(err)
		}
		strmFull := filepath.Join(strmRoot, strings.TrimSuffix(rel, ".mp4")+".strm")
		if err := os.MkdirAll(filepath.Dir(strmFull), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(strmFull, []byte("strm"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	seedItems := []*db.MediaItem{
		{ItemKey: "idxonly:1", CategoryID: "cn", Title: "直属", TargetDir: "/国产/91Tims原版福利"},
		{ItemKey: "idxonly:2", CategoryID: "cn", Title: "子目录", TargetDir: "/国产/91Tims原版福利/288VIP"},
		{ItemKey: "idxonly:sib", CategoryID: "cn", Title: "兄弟保留", TargetDir: "/国产/91Tims原版福利2"},
	}
	for _, it := range seedItems {
		if err := env.db.UpsertMediaItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	h1 := &db.HistoryItem{MediaType: "cn", Action: "ingested", OriginalName: "direct.mp4", TargetDir: "/国产/91Tims原版福利"}
	h2 := &db.HistoryItem{MediaType: "cn", Action: "ingested", OriginalName: "vip1.mp4", TargetDir: "/国产/91Tims原版福利/288VIP"}
	hSib := &db.HistoryItem{MediaType: "cn", Action: "ingested", OriginalName: "keep.mp4", TargetDir: "/国产/91Tims原版福利2"}
	for _, h := range []*db.HistoryItem{h1, h2, hSib} {
		if err := env.db.AppendReplacementHistory(ctx, h); err != nil {
			t.Fatal(err)
		}
	}

	resp, raw := env.doJSON(t, http.MethodPost, "/api/media/folders/purge", map[string]any{
		"folder":              "/国产/91Tims原版福利",
		"confirm":             true,
		"delete_source_files": false,
		"delete_local_strm":   false,
		"notify_emby":         false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("index-only purge status=%d body=%s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), `"warnings":null`) {
		t.Fatalf("warnings must serialize as [], got %s", raw)
	}
	m := decodeMap(t, raw)
	if m["ok"] != true ||
		m["folder"] != "/国产/91Tims原版福利" ||
		m["removed_items"].(float64) != 2 ||
		m["removed_histories"].(float64) != 2 ||
		m["source_deleted"] != false ||
		m["strm_deleted"].(float64) != 0 ||
		m["emby_notified"] != false {
		t.Fatalf("unexpected index-only purge response: %s", raw)
	}

	// Source files and local STRM files must all remain intact.
	for _, p := range []string{
		filepath.Join(localRoot, "国产", "91Tims原版福利", "direct.mp4"),
		filepath.Join(localRoot, "国产", "91Tims原版福利", "288VIP", "vip1.mp4"),
		filepath.Join(strmRoot, "国产", "91Tims原版福利", "direct.strm"),
		filepath.Join(strmRoot, "国产", "91Tims原版福利", "288VIP", "vip1.strm"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("index-only mode must preserve %s: %v", p, err)
		}
	}

	// Target media_items removed, target histories marked deleted_manual; sibling intact.
	remTarget, _ := env.db.FindMediaItemsUnderTargetDir(ctx, "/国产/91Tims原版福利")
	if len(remTarget) != 0 {
		t.Fatalf("expected 0 remaining target items, got %d", len(remTarget))
	}
	remSib, _ := env.db.FindMediaItemsUnderTargetDir(ctx, "/国产/91Tims原版福利2")
	if len(remSib) != 1 || remSib[0].ID != seedItems[2].ID {
		t.Fatalf("expected sibling media_item preserved, got %+v", remSib)
	}
	gotH1, _ := env.db.GetHistory(ctx, h1.ID)
	gotH2, _ := env.db.GetHistory(ctx, h2.ID)
	gotHSib, _ := env.db.GetHistory(ctx, hSib.ID)
	if gotH1.Action != "deleted_manual" || gotH2.Action != "deleted_manual" {
		t.Fatalf("expected target histories deleted_manual, got %q and %q", gotH1.Action, gotH2.Action)
	}
	if gotHSib.Action != "ingested" {
		t.Fatalf("expected sibling history untouched (ingested), got %q", gotHSib.Action)
	}
	if embyCalls != 0 {
		t.Fatalf("expected 0 Emby calls when notify_emby=false, got %d", embyCalls)
	}
}

func TestMediaFolderPurgeFullWithLocalStorageAndEmby(t *testing.T) {
	ctx := context.Background()
	localRoot := t.TempDir()
	strmRoot := t.TempDir()

	var (
		embyMu          sync.Mutex
		refreshCalled   int
		updatedPaths    []string
	)
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		embyMu.Lock()
		defer embyMu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/Library/Refresh":
			refreshCalled++
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/Library/Media/Updated":
			var payload struct {
				Updates []struct {
					Path       string `json:"Path"`
					UpdateType string `json:"UpdateType"`
				} `json:"Updates"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			for _, u := range payload.Updates {
				updatedPaths = append(updatedPaths, u.UpdateType+":"+u.Path)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(embySrv.Close)

	localCli, err := storage.NewLocalClient(localRoot)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	env := setupFolderManageTestEnv(t, func(cfg config.AppConfig) (storage.Client, error) {
		return localCli, nil
	})

	cfg, _ := env.db.LoadConfig(ctx)
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = localRoot
	cfg.CnLibrary = "/国产"
	cfg.Categories = []config.CategoryConfig{
		{ID: "cn", Name: "国产", Enabled: true, Pipeline: config.PipelineClean, Scraper: config.ScraperNone, LibraryDir: "/国产"},
	}
	cfg.Strm.Enabled = true
	cfg.Strm.OutputRoot = strmRoot
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	cfg.Emby.Enabled = true
	cfg.Emby.BaseURL = embySrv.URL
	cfg.Emby.APIKey = "emby-secret-key"
	cfg.Emby.PathMappings = []config.PathMapping{
		{CloudPrefix: "/国产", EmbyPrefix: "/media/strm/国产"},
	}
	cfg.Normalize()
	if err := env.db.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	// Seed 25 items across nested subdirectories (proving >20 items are purged in one folder delete!)
	// plus 1 sibling folder that must remain completely untouched.
	subdirs := []string{
		"/国产/91Tims原版福利",
		"/国产/91Tims原版福利/288VIP",
		"/国产/91Tims原版福利/288VIP/特典",
	}
	const totalTargetItems = 25
	histIDs := make([]int64, 0, totalTargetItems)
	for i := 0; i < totalTargetItems; i++ {
		dir := subdirs[i%len(subdirs)]
		fname := "ep-" + strconv.Itoa(i+1) + ".mp4"
		relOS := filepath.FromSlash(strings.TrimPrefix(dir, "/"))

		srcFile := filepath.Join(localRoot, relOS, fname)
		if err := os.MkdirAll(filepath.Dir(srcFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(srcFile, []byte("video-data"), 0o644); err != nil {
			t.Fatal(err)
		}

		strmFile := filepath.Join(strmRoot, relOS, strings.TrimSuffix(fname, ".mp4")+".strm")
		if err := os.MkdirAll(filepath.Dir(strmFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(strmFile, []byte("http://strm"), 0o644); err != nil {
			t.Fatal(err)
		}

		h := &db.HistoryItem{
			MediaType:    "cn",
			Action:       "ingested",
			OriginalName: fname,
			TargetDir:    dir,
		}
		if err := env.db.AppendReplacementHistory(ctx, h); err != nil {
			t.Fatal(err)
		}
		histIDs = append(histIDs, h.ID)

		it := &db.MediaItem{
			HistoryID:    h.ID,
			ItemKey:      fmt.Sprintf("full:%d", i+1),
			CategoryID:   "cn",
			Title:        fmt.Sprintf("作品-%d", i+1),
			TargetDir:    dir,
			StorageScope: localCli.StorageInstanceID(),
		}
		if err := env.db.UpsertMediaItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}

	// Sibling folder to verify strict isolation.
	sibSrc := filepath.Join(localRoot, "国产", "91Tims原版福利2", "keep.mp4")
	if err := os.MkdirAll(filepath.Dir(sibSrc), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sibSrc, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	sibStrm := filepath.Join(strmRoot, "国产", "91Tims原版福利2", "keep.strm")
	if err := os.MkdirAll(filepath.Dir(sibStrm), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sibStrm, []byte("keep-strm"), 0o644); err != nil {
		t.Fatal(err)
	}
	sibItem := &db.MediaItem{
		ItemKey:      "full:sibling",
		CategoryID:   "cn",
		Title:        "兄弟作品",
		TargetDir:    "/国产/91Tims原版福利2",
		StorageScope: localCli.StorageInstanceID(),
	}
	if err := env.db.UpsertMediaItem(ctx, sibItem); err != nil {
		t.Fatal(err)
	}
	sibHist := &db.HistoryItem{
		MediaType:    "cn",
		Action:       "ingested",
		OriginalName: "keep.mp4",
		TargetDir:    "/国产/91Tims原版福利2",
	}
	if err := env.db.AppendReplacementHistory(ctx, sibHist); err != nil {
		t.Fatal(err)
	}

	// Omit optional booleans so default true for delete_source_files, delete_local_strm, notify_emby is exercised.
	resp, raw := env.doJSON(t, http.MethodPost, "/api/media/folders/purge", map[string]any{
		"folder":  "/国产/91Tims原版福利",
		"confirm": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("full purge status=%d body=%s", resp.StatusCode, raw)
	}
	m := decodeMap(t, raw)
	if m["ok"] != true ||
		m["folder"] != "/国产/91Tims原版福利" ||
		m["removed_items"].(float64) != totalTargetItems ||
		m["removed_histories"].(float64) != totalTargetItems ||
		m["source_deleted"] != true ||
		m["strm_deleted"].(float64) != 1 ||
		m["emby_notified"] != true {
		t.Fatalf("unexpected full purge response: %s", raw)
	}
	if warns, _ := m["warnings"].([]any); len(warns) != 0 {
		t.Fatalf("expected 0 warnings, got %v", warns)
	}

	// 1. Entire source directory tree deleted in one step, category root & sibling preserved.
	if _, err := os.Stat(filepath.Join(localRoot, "国产", "91Tims原版福利")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected source folder deleted, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(localRoot, "国产")); err != nil {
		t.Fatalf("category root in localRoot must remain intact: %v", err)
	}
	if _, err := os.Stat(sibSrc); err != nil {
		t.Fatalf("sibling source file must remain intact: %v", err)
	}

	// 2. Entire local STRM folder tree deleted, category root & sibling STRM preserved.
	if _, err := os.Stat(filepath.Join(strmRoot, "国产", "91Tims原版福利")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected local STRM folder deleted, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(strmRoot, "国产")); err != nil {
		t.Fatalf("category root in strmRoot must remain intact: %v", err)
	}
	if _, err := os.Stat(sibStrm); err != nil {
		t.Fatalf("sibling STRM file must remain intact: %v", err)
	}

	// 3. DB media_items cleaned & histories marked deleted_manual; sibling preserved.
	remItems, _ := env.db.FindMediaItemsUnderTargetDir(ctx, "/国产/91Tims原版福利")
	if len(remItems) != 0 {
		t.Fatalf("expected 0 remaining target items, got %d", len(remItems))
	}
	for _, hid := range histIDs {
		h, gErr := env.db.GetHistory(ctx, hid)
		if gErr != nil {
			t.Fatalf("GetHistory(%d): %v", hid, gErr)
		}
		if h.Action != "deleted_manual" {
			t.Fatalf("history #%d action=%q want deleted_manual", hid, h.Action)
		}
	}
	if _, err := env.db.GetMediaItem(ctx, sibItem.ID); err != nil {
		t.Fatalf("sibling media item must remain: %v", err)
	}
	gotSibH, _ := env.db.GetHistory(ctx, sibHist.ID)
	if gotSibH.Action != "ingested" {
		t.Fatalf("sibling history action=%q want ingested", gotSibH.Action)
	}

	// 4. Emby refresh & deleted path notification triggered.
	embyMu.Lock()
	gotRefresh := refreshCalled
	gotUpdated := append([]string(nil), updatedPaths...)
	embyMu.Unlock()
	if gotRefresh == 0 {
		t.Fatalf("expected Emby /Library/Refresh to be called")
	}
	if !slices.Contains(gotUpdated, "Deleted:/media/strm/国产/91Tims原版福利") {
		t.Fatalf("expected Emby Deleted path notification, got %v", gotUpdated)
	}
}
