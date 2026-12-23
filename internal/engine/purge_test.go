package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func mustWriteFile(t *testing.T, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", p, err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", p, err)
	}
}

func assertPathExists(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); err != nil {
		t.Fatalf("expected path %s to exist, err=%v", p, err)
	}
}

func assertPathMissing(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected path %s to be deleted, err=%v", p, err)
	}
}

func newPurgeTestConfig(strmRoot string, embyBaseURL string) config.AppConfig {
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok-test"
	cfg.JavLibrary = "/115/JAV"
	cfg.CnLibrary = "/115/国产"
	for i := range cfg.Categories {
		switch cfg.Categories[i].ID {
		case "jav":
			cfg.Categories[i].LibraryDir = "/115/JAV"
		case "cn":
			cfg.Categories[i].LibraryDir = "/115/国产"
		}
	}
	cfg.Strm.Enabled = true
	cfg.Strm.OutputRoot = strmRoot
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	cfg.Emby.Enabled = embyBaseURL != ""
	cfg.Emby.BaseURL = embyBaseURL
	cfg.Emby.APIKey = "emby-test-key"
	cfg.Emby.PathMappings = []config.PathMapping{
		{CloudPrefix: "/115/JAV", EmbyPrefix: "/media/jav"},
		{CloudPrefix: "/115/国产", EmbyPrefix: "/media/strm/国产"},
	}
	return cfg
}

func TestPurgeMediaItemConfirmRequired(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ms := newMockStorage(config.BackendCD2)
	dirID := ms.ensurePath("/115/JAV/SSIS-001")
	vidID := ms.addFile(dirID, "SSIS-001.mp4", 1024, 100)

	cfg := newPurgeTestConfig(t.TempDir(), "")
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	item := &db.MediaItem{
		CategoryID:  "jav",
		Number:      "SSIS-001",
		Title:       "Work 1",
		TargetDir:   "/115/JAV/SSIS-001",
		TargetDirID: dirID,
		FileSize:    1024,
	}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertMediaFile(ctx, &db.MediaFile{
		MediaItemID:   item.ID,
		FileKey:       "v1",
		Kind:          "video",
		FileName:      "SSIS-001.mp4",
		FilePath:      vidID,
		StorageFileID: vidID,
		Size:          1024,
	}); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	_, err = eng.PurgeMediaItem(ctx, item.ID, PurgeMediaRequest{Confirm: false, DeleteLocalStrm: true, NotifyEmby: true})
	if !errors.Is(err, ErrPurgeConfirmRequired) {
		t.Fatalf("expected ErrPurgeConfirmRequired, got %v", err)
	}
	if !ms.exists(vidID) {
		t.Fatalf("cloud file must remain untouched when confirm=false")
	}
	if _, err := database.GetMediaItem(ctx, item.ID); err != nil {
		t.Fatalf("media_item must remain in DB when confirm=false: %v", err)
	}
}

func TestPurgeMediaItemSingleJAVFullCleanupAndEmbyNotify(t *testing.T) {
	ctx := context.Background()

	type embyUpdate struct {
		Path       string `json:"Path"`
		UpdateType string `json:"UpdateType"`
	}
	var (
		embyMu      sync.Mutex
		embyUpdates []embyUpdate
	)
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/Library/Media/Updated" {
			body, _ := io.ReadAll(r.Body)
			var payload struct {
				Updates []embyUpdate `json:"Updates"`
			}
			_ = json.Unmarshal(body, &payload)
			embyMu.Lock()
			embyUpdates = append(embyUpdates, payload.Updates...)
			embyMu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.NotFound(w, r)
	}))
	defer embySrv.Close()

	dataDir := t.TempDir()
	strmRoot := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ms := newMockStorage(config.BackendCD2)
	dirID := ms.ensurePath("/115/JAV/三上悠亚/SSIS-001")
	vidID := ms.addFile(dirID, "SSIS-001.mp4", 4096, 100)
	subID := ms.addFile(dirID, "SSIS-001.zh.srt", 128, 100)
	posterID := ms.addFile(dirID, "poster.jpg", 256, 100)
	fanartID := ms.addFile(dirID, "fanart.jpg", 512, 100)
	nfoID := ms.addFile(dirID, "movie.nfo", 200, 100)
	efDirID := ms.addDir(dirID, "extrafanart", 100)
	ef1ID := ms.addFile(efDirID, "extrafanart-1.jpg", 300, 100)

	cfg := newPurgeTestConfig(strmRoot, embySrv.URL)
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	root := &db.LibraryRoot{
		Name:       "JAV Lib",
		CategoryID: "jav",
		Backend:    config.BackendCD2,
		RootKind:   "library",
		RootPath:   "/115/JAV",
		ItemCount:  1,
		TotalBytes: 4096,
	}
	if err := database.UpsertLibraryRoot(ctx, root); err != nil {
		t.Fatal(err)
	}

	hist := &db.HistoryItem{
		DryRun:    false,
		MediaType: "jav",
		Action:    "ingested",
		JavNumber: "SSIS-001",
		TargetDir: "/115/JAV/三上悠亚/SSIS-001",
	}
	if err := database.AppendReplacementHistory(ctx, hist); err != nil {
		t.Fatal(err)
	}

	item := &db.MediaItem{
		HistoryID:    hist.ID,
		RootID:       root.ID,
		CategoryID:   "jav",
		Number:       "SSIS-001",
		Title:        "SSIS-001 Test",
		TargetDir:    "/115/JAV/三上悠亚/SSIS-001",
		TargetDirID:  dirID,
		FileSize:     4096,
		StorageScope: "cd2:127.0.0.1:19798",
	}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	for _, mf := range []*db.MediaFile{
		{MediaItemID: item.ID, FileKey: "v1", Kind: "video", FileName: "SSIS-001.mp4", FilePath: vidID, StorageFileID: vidID, Size: 4096},
		{MediaItemID: item.ID, FileKey: "s1", Kind: "subtitle", FileName: "SSIS-001.zh.srt", FilePath: subID, StorageFileID: subID, Size: 128},
	} {
		if err := database.UpsertMediaFile(ctx, mf); err != nil {
			t.Fatal(err)
		}
	}

	// Create local STRM + sidecars + extrafanart + WebUI cover cache.
	localWorkDir := filepath.Join(strmRoot, "JAV", "三上悠亚", "SSIS-001")
	mustWriteFile(t, filepath.Join(localWorkDir, "SSIS-001.strm"), []byte("http://example/play"))
	mustWriteFile(t, filepath.Join(localWorkDir, "poster.jpg"), []byte("poster"))
	mustWriteFile(t, filepath.Join(localWorkDir, "fanart.jpg"), []byte("fanart"))
	mustWriteFile(t, filepath.Join(localWorkDir, "movie.nfo"), []byte("<movie/>"))
	mustWriteFile(t, filepath.Join(localWorkDir, "extrafanart", "extrafanart-1.jpg"), []byte("ef1"))

	cachePoster := filepath.Join(dataDir, "covers", cover.CachePosterName(hist.ID))
	cacheFanart := filepath.Join(dataDir, "covers", fmt.Sprintf("h_%d_fanart.jpg", hist.ID))
	mustWriteFile(t, cachePoster, []byte("cached-poster"))
	mustWriteFile(t, cacheFanart, []byte("cached-fanart"))

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	res, err := eng.PurgeMediaItem(ctx, item.ID, PurgeMediaRequest{
		Confirm:         true,
		DeleteLocalStrm: true,
		NotifyEmby:      true,
	})
	if err != nil {
		t.Fatalf("PurgeMediaItem failed: %v", err)
	}
	eng.WaitBackground()

	if !res.OK || res.ItemID != item.ID || res.CloudDeletedFiles != 6 || res.CloudDeletedDirs != 2 || !res.EmbyNotified {
		t.Fatalf("unexpected PurgeMediaResult: %+v", res)
	}
	for _, deletedID := range []string{vidID, subID, posterID, fanartID, nfoID, ef1ID, efDirID, dirID} {
		if ms.exists(deletedID) {
			t.Fatalf("expected cloud node %s deleted", deletedID)
		}
	}
	if !ms.exists("/115/JAV") {
		t.Fatalf("library root /115/JAV must survive")
	}

	assertPathMissing(t, localWorkDir)
	assertPathMissing(t, cachePoster)
	assertPathMissing(t, cacheFanart)
	assertPathExists(t, strmRoot)

	if _, err := database.GetMediaItem(ctx, item.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected media_item deleted, got err=%v", err)
	}
	gotHist, err := database.GetHistory(ctx, hist.ID)
	if err != nil || gotHist.Action != "deleted_manual" {
		t.Fatalf("expected history action=deleted_manual, got (%+v, %v)", gotHist, err)
	}
	gotRoot, err := database.GetLibraryRoot(ctx, root.ID)
	if err != nil || gotRoot.ItemCount != 0 || gotRoot.TotalBytes != 0 {
		t.Fatalf("expected refreshed root stats (0, 0), got (%+v, %v)", gotRoot, err)
	}

	embyMu.Lock()
	defer embyMu.Unlock()
	hasDeleted := false
	hasParentModified := false
	for _, u := range embyUpdates {
		if u.Path == "/media/jav/三上悠亚/SSIS-001" && u.UpdateType == "Deleted" {
			hasDeleted = true
		}
		if u.Path == "/media/jav/三上悠亚" && u.UpdateType == "Modified" {
			hasParentModified = true
		}
	}
	if !hasDeleted || !hasParentModified {
		t.Fatalf("expected Emby Deleted + parent Modified updates, got %+v", embyUpdates)
	}
}

func TestPurgeMediaItemSharedDirectoryPreservesSibling(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	strmRoot := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ms := newMockStorage(config.BackendCD2)
	sharedDir := ms.ensurePath("/115/JAV/shared")
	v1 := ms.addFile(sharedDir, "SSIS-001.mp4", 2000, 100)
	v1Poster := ms.addFile(sharedDir, "SSIS-001-poster.jpg", 100, 100)
	v1Nfo := ms.addFile(sharedDir, "SSIS-001.nfo", 100, 100)
	v2 := ms.addFile(sharedDir, "SSIS-002.mp4", 3000, 100)
	v2Poster := ms.addFile(sharedDir, "SSIS-002-poster.jpg", 100, 100)
	sharedPoster := ms.addFile(sharedDir, "poster.jpg", 100, 100)
	sharedNfo := ms.addFile(sharedDir, "movie.nfo", 100, 100)

	cfg := newPurgeTestConfig(strmRoot, "")
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	item1 := &db.MediaItem{
		ItemKey:     "k-1",
		CategoryID:  "jav",
		Number:      "SSIS-001",
		TargetDir:   "/115/JAV/shared",
		TargetDirID: sharedDir,
		FileSize:    2000,
	}
	item2 := &db.MediaItem{
		ItemKey:     "k-2",
		CategoryID:  "jav",
		Number:      "SSIS-002",
		TargetDir:   "/115/JAV/shared",
		TargetDirID: sharedDir,
		FileSize:    3000,
	}
	if err := database.UpsertMediaItem(ctx, item1); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertMediaItem(ctx, item2); err != nil {
		t.Fatal(err)
	}
	_ = database.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: item1.ID, FileKey: "v1", Kind: "video", FileName: "SSIS-001.mp4", FilePath: v1, StorageFileID: v1, Size: 2000})
	_ = database.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: item2.ID, FileKey: "v2", Kind: "video", FileName: "SSIS-002.mp4", FilePath: v2, StorageFileID: v2, Size: 3000})
	_ = database.UpsertMediaAsset(ctx, &db.MediaAsset{MediaItemID: item1.ID, Kind: "poster", AssetKey: "SSIS-001-poster.jpg", LocalPath: v1Poster, CloudFileID: v1Poster, Status: "present"})
	_ = database.UpsertMediaAsset(ctx, &db.MediaAsset{MediaItemID: item1.ID, Kind: "nfo", AssetKey: "SSIS-001.nfo", LocalPath: v1Nfo, CloudFileID: v1Nfo, Status: "present"})
	// Shared poster.jpg referenced only on item1 in DB must STILL be preserved because otherItems > 0!
	_ = database.UpsertMediaAsset(ctx, &db.MediaAsset{MediaItemID: item1.ID, Kind: "poster", AssetKey: "poster.jpg", LocalPath: sharedPoster, CloudFileID: sharedPoster, Status: "present"})

	localShared := filepath.Join(strmRoot, "JAV", "shared")
	mustWriteFile(t, filepath.Join(localShared, "SSIS-001.strm"), []byte("1"))
	mustWriteFile(t, filepath.Join(localShared, "SSIS-001-poster.jpg"), []byte("p1"))
	mustWriteFile(t, filepath.Join(localShared, "SSIS-001.nfo"), []byte("n1"))
	mustWriteFile(t, filepath.Join(localShared, "SSIS-002.strm"), []byte("2"))
	mustWriteFile(t, filepath.Join(localShared, "poster.jpg"), []byte("shared"))

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	res, err := eng.PurgeMediaItem(ctx, item1.ID, PurgeMediaRequest{Confirm: true, DeleteLocalStrm: true, NotifyEmby: false})
	if err != nil {
		t.Fatalf("PurgeMediaItem failed: %v", err)
	}
	if res.CloudDeletedFiles != 3 || res.CloudDeletedDirs != 0 || res.LocalDeletedFiles != 3 || res.LocalDeletedDirs != 0 {
		t.Fatalf("unexpected shared purge result: %+v", res)
	}
	if ms.exists(v1) || ms.exists(v1Poster) || ms.exists(v1Nfo) {
		t.Fatalf("expected item1 cloud files deleted")
	}
	for _, keep := range []string{sharedDir, v2, v2Poster, sharedPoster, sharedNfo} {
		if !ms.exists(keep) {
			t.Fatalf("expected sibling/shared cloud node %s preserved", keep)
		}
	}
	assertPathMissing(t, filepath.Join(localShared, "SSIS-001.strm"))
	assertPathMissing(t, filepath.Join(localShared, "SSIS-001-poster.jpg"))
	assertPathMissing(t, filepath.Join(localShared, "SSIS-001.nfo"))
	assertPathExists(t, filepath.Join(localShared, "SSIS-002.strm"))
	assertPathExists(t, filepath.Join(localShared, "poster.jpg"))
	if _, err := database.GetMediaItem(ctx, item2.ID); err != nil {
		t.Fatalf("expected sibling media_item preserved: %v", err)
	}
}

func TestPurgeMediaItemStorageMismatchAndProtectedRoot(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ms := newMockStorage(config.BackendCD2)
	workDir := ms.ensurePath("/115/JAV/SSIS-001")
	workVid := ms.addFile(workDir, "SSIS-001.mp4", 1000, 100)
	rootDir := ms.ensurePath("/115/JAV")
	rootVid := ms.addFile(rootDir, "root-file.mp4", 1000, 100)

	cfg := newPurgeTestConfig(t.TempDir(), "")
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	mismatchItem := &db.MediaItem{
		ItemKey:      "mismatch-1",
		CategoryID:   "jav",
		Number:       "SSIS-001",
		TargetDir:    "/115/JAV/SSIS-001",
		TargetDirID:  workDir,
		StorageScope: "cd2:10.0.0.99:19798",
	}
	if err := database.UpsertMediaItem(ctx, mismatchItem); err != nil {
		t.Fatal(err)
	}

	rootItem := &db.MediaItem{
		ItemKey:     "root-1",
		CategoryID:  "jav",
		Number:      "ROOT-001",
		TargetDir:   "/115/JAV",
		TargetDirID: rootDir,
	}
	if err := database.UpsertMediaItem(ctx, rootItem); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	if _, err := eng.PurgeMediaItem(ctx, mismatchItem.ID, PurgeMediaRequest{Confirm: true}); !errors.Is(err, ErrPurgeStorageMismatch) {
		t.Fatalf("expected ErrPurgeStorageMismatch, got %v", err)
	}
	if !ms.exists(workVid) {
		t.Fatalf("mismatch item cloud file must remain untouched")
	}

	if _, err := eng.PurgeMediaItem(ctx, rootItem.ID, PurgeMediaRequest{Confirm: true}); !errors.Is(err, ErrPurgeRootProtected) {
		t.Fatalf("expected ErrPurgeRootProtected, got %v", err)
	}
	if !ms.exists(rootDir) || !ms.exists(rootVid) {
		t.Fatalf("protected root dir and file must remain untouched")
	}
}

func TestBatchPurgeMediaItems(t *testing.T) {
	ctx := context.Background()
	strmRoot := t.TempDir()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ms := newMockStorage(config.BackendCD2)
	cfg := newPurgeTestConfig(strmRoot, "")
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	// > 20 unique IDs -> ErrPurgeBatchLimitExceeded
	tooMany := make([]int64, 21)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	if _, err := eng.BatchPurgeMediaItems(ctx, tooMany, PurgeMediaRequest{Confirm: true}); !errors.Is(err, ErrPurgeBatchLimitExceeded) {
		t.Fatalf("expected ErrPurgeBatchLimitExceeded, got %v", err)
	}

	// Create 2 real items + test dedup + 1 missing ID.
	var ids []int64
	for i := 1; i <= 2; i++ {
		num := fmt.Sprintf("SSIS-10%d", i)
		dir := ms.ensurePath("/115/JAV/" + num)
		vid := ms.addFile(dir, num+".mp4", 1000, 100)
		it := &db.MediaItem{
			ItemKey:     "batch-" + num,
			CategoryID:  "jav",
			Number:      num,
			TargetDir:   "/115/JAV/" + num,
			TargetDirID: dir,
			FileSize:    1000,
		}
		if err := database.UpsertMediaItem(ctx, it); err != nil {
			t.Fatal(err)
		}
		if err := database.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: it.ID, Kind: "video", FileName: num + ".mp4", FilePath: vid, StorageFileID: vid, Size: 1000}); err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, filepath.Join(strmRoot, "JAV", num, num+".strm"), []byte("strm"))
		ids = append(ids, it.ID)
	}

	res, err := eng.BatchPurgeMediaItems(ctx, []int64{ids[0], ids[0], ids[1], 99999}, PurgeMediaRequest{Confirm: true, DeleteLocalStrm: true})
	if err != nil {
		t.Fatalf("BatchPurgeMediaItems error: %v", err)
	}
	if res.OK || res.Total != 3 || res.Succeeded != 2 || res.Failed != 1 || res.CloudDeletedFiles != 2 || res.LocalDeletedFiles != 2 {
		t.Fatalf("unexpected BatchPurgeMediaResult: %+v", res)
	}
}

func TestEmbyDeletedWebhookDisabledAndProtectedRoot(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ms := newMockStorage(config.BackendCD2)
	dir := ms.ensurePath("/115/国产/合集A")
	vid := ms.addFile(dir, "01.mp4", 1000, 100)

	cfg := newPurgeTestConfig(t.TempDir(), "")
	cfg.Emby.WebhookDeleteEnabled = false
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	// Disabled switch -> skips cleanly
	st := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "e1", Path: "/media/strm/国产/合集A/01.strm"},
	})
	if st.Queued || st.SkippedReason != "disabled" {
		t.Fatalf("expected disabled status, got %+v", st)
	}
	eng.WaitBackground()
	if !ms.exists(vid) {
		t.Fatalf("cloud file must remain untouched when disabled")
	}

	// Enabled switch + protected root -> refused
	cfg.Emby.WebhookDeleteEnabled = true
	stRoot := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "e-root", Path: "/media/strm/国产", IsFolder: true},
	})
	if stRoot.Queued || stRoot.SkippedReason != "protected_root" {
		t.Fatalf("expected protected_root status, got %+v", stRoot)
	}

	// Unmapped path -> unmapped_path
	stUnmapped := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "e-unmap", Path: "/unrelated/dir/movie.strm"},
	})
	if stUnmapped.Queued || stUnmapped.SkippedReason != "unmapped_path" {
		t.Fatalf("expected unmapped_path status, got %+v", stUnmapped)
	}
}

func TestEmbyDeletedWebhookMultiVideoCNPartialAndLastVideo(t *testing.T) {
	ctx := context.Background()
	strmRoot := t.TempDir()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	var notifyHits atomic.Int32
	notifySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		notifyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer notifySrv.Close()

	ms := newMockStorage(config.BackendCD2)
	cnDir := ms.ensurePath("/115/国产/某合集")
	v1 := ms.addFile(cnDir, "01.mp4", 1000, 100)
	v2 := ms.addFile(cnDir, "02.mp4", 2000, 100)
	v2Poster := ms.addFile(cnDir, "02-poster.jpg", 120, 100)
	v2Nfo := ms.addFile(cnDir, "02.nfo", 80, 100)
	v2Sub := ms.addFile(cnDir, "02.zh.srt", 40, 100)
	v3 := ms.addFile(cnDir, "03.mp4", 3000, 100)
	folderPoster := ms.addFile(cnDir, "poster.jpg", 200, 100)
	folderFanart := ms.addFile(cnDir, "fanart.jpg", 200, 100)
	folderNfo := ms.addFile(cnDir, "movie.nfo", 200, 100)

	cfg := newPurgeTestConfig(strmRoot, "")
	cfg.Emby.WebhookDeleteEnabled = true
	cfg.Emby.WebhookDeleteMaxOps = 10
	cfg.Notify.Enabled = true
	cfg.Notify.NotifyOnSuccess = true
	cfg.Notify.WebhookEnabled = true
	cfg.Notify.WebhookURL = notifySrv.URL
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	hist := &db.HistoryItem{
		DryRun:    false,
		MediaType: "cn",
		Action:    "ingested",
		TargetDir: "/115/国产/某合集",
	}
	if err := database.AppendReplacementHistory(ctx, hist); err != nil {
		t.Fatal(err)
	}

	item := &db.MediaItem{
		HistoryID:   hist.ID,
		ItemKey:     "cn-coll-1",
		CategoryID:  "cn",
		Title:       "某合集",
		TargetDir:   "/115/国产/某合集",
		TargetDirID: cnDir,
		FileSize:    6000,
	}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	for _, mf := range []*db.MediaFile{
		{MediaItemID: item.ID, FileKey: "f1", Kind: "video", FileName: "01.mp4", FilePath: v1, StorageFileID: v1, Size: 1000, Part: 1},
		{MediaItemID: item.ID, FileKey: "f2", Kind: "video", FileName: "02.mp4", FilePath: v2, StorageFileID: v2, Size: 2000, Part: 2},
		{MediaItemID: item.ID, FileKey: "f2s", Kind: "subtitle", FileName: "02.zh.srt", FilePath: v2Sub, StorageFileID: v2Sub, Size: 40},
		{MediaItemID: item.ID, FileKey: "f3", Kind: "video", FileName: "03.mp4", FilePath: v3, StorageFileID: v3, Size: 3000, Part: 3},
	} {
		if err := database.UpsertMediaFile(ctx, mf); err != nil {
			t.Fatal(err)
		}
	}

	localCNDir := filepath.Join(strmRoot, "国产", "某合集")
	mustWriteFile(t, filepath.Join(localCNDir, "01.strm"), []byte("1"))
	mustWriteFile(t, filepath.Join(localCNDir, "02.strm"), []byte("2"))
	mustWriteFile(t, filepath.Join(localCNDir, "02-poster.jpg"), []byte("p2"))
	mustWriteFile(t, filepath.Join(localCNDir, "02.nfo"), []byte("n2"))
	mustWriteFile(t, filepath.Join(localCNDir, "02.zh.srt"), []byte("s2"))
	mustWriteFile(t, filepath.Join(localCNDir, "03.strm"), []byte("3"))
	mustWriteFile(t, filepath.Join(localCNDir, "poster.jpg"), []byte("folder-poster"))

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	// Step 1: Delete ONLY 02.strm from multi-video CN folder.
	st := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "emby-02", Type: "Movie", Path: "/media/strm/国产/某合集/02.strm"},
	})
	if !st.Queued {
		t.Fatalf("expected queued=true for 02.strm, got %+v", st)
	}
	eng.WaitBackground()

	// Verify ONLY 02.* deleted, siblings and folder sidecars preserved!
	for _, gone := range []string{v2, v2Poster, v2Nfo, v2Sub} {
		if ms.exists(gone) {
			t.Fatalf("expected cloud file %s deleted", gone)
		}
	}
	for _, kept := range []string{cnDir, v1, v3, folderPoster, folderFanart, folderNfo} {
		if !ms.exists(kept) {
			t.Fatalf("expected sibling/folder cloud node %s preserved", kept)
		}
	}
	assertPathMissing(t, filepath.Join(localCNDir, "02.strm"))
	assertPathMissing(t, filepath.Join(localCNDir, "02-poster.jpg"))
	assertPathMissing(t, filepath.Join(localCNDir, "02.nfo"))
	assertPathMissing(t, filepath.Join(localCNDir, "02.zh.srt"))
	assertPathExists(t, filepath.Join(localCNDir, "01.strm"))
	assertPathExists(t, filepath.Join(localCNDir, "03.strm"))
	assertPathExists(t, filepath.Join(localCNDir, "poster.jpg"))

	gotItem, err := database.GetMediaItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("expected media_item still present after partial delete: %v", err)
	}
	if gotItem.FileSize != 4000 {
		t.Fatalf("expected recomputed item.FileSize=4000, got %d", gotItem.FileSize)
	}
	remFiles, _ := database.ListMediaFiles(ctx, item.ID)
	if len(remFiles) != 2 {
		t.Fatalf("expected 2 remaining media_files (01.mp4, 03.mp4), got %+v", remFiles)
	}

	// Step 2: Delete 01.strm (still 1 video left).
	st1 := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "emby-01", Type: "Movie", Path: "/media/strm/国产/某合集/01.strm"},
	})
	if !st1.Queued {
		t.Fatalf("expected queued=true for 01.strm, got %+v", st1)
	}
	eng.WaitBackground()
	if !ms.exists(v3) || !ms.exists(folderPoster) {
		t.Fatalf("expected 03.mp4 and folder poster preserved while 1 video remains")
	}

	// Step 3: Delete LAST remaining video 03.strm -> full folder & DB cleanup!
	st3 := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "emby-03", Type: "Movie", Path: "/media/strm/国产/某合集/03.strm"},
	})
	if !st3.Queued {
		t.Fatalf("expected queued=true for 03.strm, got %+v", st3)
	}
	eng.WaitBackground()

	for _, gone := range []string{v3, folderPoster, folderFanart, folderNfo, cnDir} {
		if ms.exists(gone) {
			t.Fatalf("expected %s deleted after last video removed", gone)
		}
	}
	assertPathMissing(t, localCNDir)
	if _, err := database.GetMediaItem(ctx, item.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected media_item deleted after last video removed, got %v", err)
	}
	gotHist, err := database.GetHistory(ctx, hist.ID)
	if err != nil || gotHist.Action != "deleted_emby" {
		t.Fatalf("expected history action=deleted_emby, got (%+v, %v)", gotHist, err)
	}
	if notifyHits.Load() < 3 {
		t.Fatalf("expected push notifications dispatched on Emby linked deletes, got %d", notifyHits.Load())
	}
}

func TestEmbyDeletedWebhookFolderDeleteIndexedAndUnindexed(t *testing.T) {
	ctx := context.Background()
	strmRoot := t.TempDir()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ms := newMockStorage(config.BackendCD2)
	indexedDir := ms.ensurePath("/115/国产/已索引合集")
	idxV1 := ms.addFile(indexedDir, "01.mp4", 1000, 100)
	idxV2 := ms.addFile(indexedDir, "02.mp4", 1000, 100)
	idxPoster := ms.addFile(indexedDir, "poster.jpg", 100, 100)

	unindexedDir := ms.ensurePath("/115/国产/未索引目录")
	unidxFile := ms.addFile(unindexedDir, "secret.mp4", 1000, 100)

	cfg := newPurgeTestConfig(strmRoot, "")
	cfg.Emby.WebhookDeleteEnabled = true
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	hist := &db.HistoryItem{
		DryRun:    false,
		MediaType: "cn",
		Action:    "ingested",
		TargetDir: "/115/国产/已索引合集",
	}
	if err := database.AppendReplacementHistory(ctx, hist); err != nil {
		t.Fatal(err)
	}
	item := &db.MediaItem{
		HistoryID:   hist.ID,
		ItemKey:     "cn-indexed-folder",
		CategoryID:  "cn",
		Title:       "已索引合集",
		TargetDir:   "/115/国产/已索引合集",
		TargetDirID: indexedDir,
		FileSize:    2000,
	}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: item.ID, Kind: "video", FileName: "01.mp4", FilePath: idxV1, StorageFileID: idxV1, Size: 1000}); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: item.ID, Kind: "video", FileName: "02.mp4", FilePath: idxV2, StorageFileID: idxV2, Size: 1000}); err != nil {
		t.Fatal(err)
	}

	localIndexed := filepath.Join(strmRoot, "国产", "已索引合集")
	mustWriteFile(t, filepath.Join(localIndexed, "01.strm"), []byte("1"))
	mustWriteFile(t, filepath.Join(localIndexed, "02.strm"), []byte("2"))
	mustWriteFile(t, filepath.Join(localIndexed, "poster.jpg"), []byte("p"))

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	// Indexed folder delete -> purges whole collection
	st := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "f-idx", Type: "Folder", IsFolder: true, Path: "/media/strm/国产/已索引合集"},
	})
	if !st.Queued {
		t.Fatalf("expected queued=true for indexed folder, got %+v", st)
	}
	eng.WaitBackground()

	for _, gone := range []string{idxV1, idxV2, idxPoster, indexedDir} {
		if ms.exists(gone) {
			t.Fatalf("expected indexed folder node %s deleted", gone)
		}
	}
	assertPathMissing(t, localIndexed)
	if _, err := database.GetMediaItem(ctx, item.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected indexed media_item deleted")
	}
	if gh, err := database.GetHistory(ctx, hist.ID); err != nil || gh.Action != "deleted_emby" {
		t.Fatalf("expected history deleted_emby, got (%+v, %v)", gh, err)
	}

	// Unindexed folder delete -> refused safely!
	stUnidx := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "f-unidx", Type: "Folder", IsFolder: true, Path: "/media/strm/国产/未索引目录"},
	})
	if !stUnidx.Queued {
		t.Fatalf("expected queued=true (evaluated async inside lock), got %+v", stUnidx)
	}
	eng.WaitBackground()
	if !ms.exists(unindexedDir) || !ms.exists(unidxFile) {
		t.Fatalf("unindexed folder and its files MUST NOT be deleted")
	}
}

func TestEmbyDeletedWebhookSelfDeleteEchoAndCircuitBreaker(t *testing.T) {
	ctx := context.Background()
	strmRoot := t.TempDir()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	var alertHits atomic.Int32
	alertSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		alertHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer alertSrv.Close()

	ms := newMockStorage(config.BackendCD2)
	cfg := newPurgeTestConfig(strmRoot, "")
	cfg.Emby.WebhookDeleteEnabled = true
	cfg.Emby.WebhookDeleteMaxOps = 2
	cfg.Notify.Enabled = true
	cfg.Notify.NotifyOnSuccess = false
	cfg.Notify.WebhookEnabled = true
	cfg.Notify.WebhookURL = alertSrv.URL
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	makeItem := func(num string) (*db.MediaItem, string) {
		d := ms.ensurePath("/115/JAV/" + num)
		v := ms.addFile(d, num+".mp4", 1000, 100)
		it := &db.MediaItem{
			ItemKey:     "cb-" + num,
			CategoryID:  "jav",
			Number:      num,
			TargetDir:   "/115/JAV/" + num,
			TargetDirID: d,
			FileSize:    1000,
		}
		if err := database.UpsertMediaItem(ctx, it); err != nil {
			t.Fatal(err)
		}
		if err := database.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: it.ID, Kind: "video", FileName: num + ".mp4", FilePath: v, StorageFileID: v, Size: 1000}); err != nil {
			t.Fatal(err)
		}
		return it, v
	}

	item0, _ := makeItem("SSIS-000")
	_, vid1 := makeItem("SSIS-001")
	_, vid2 := makeItem("SSIS-002")
	_, vid3 := makeItem("SSIS-003")

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
		WithNowFunc(func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return now
		}),
	)

	// 1. UI purge SSIS-000 -> immediate echo webhook MUST be suppressed and NOT consume circuit breaker!
	if _, err := eng.PurgeMediaItem(ctx, item0.ID, PurgeMediaRequest{Confirm: true, DeleteLocalStrm: true, NotifyEmby: false}); err != nil {
		t.Fatalf("PurgeMediaItem item0: %v", err)
	}
	echoSt := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "e0", Type: "Movie", Path: "/media/jav/SSIS-000/SSIS-000.strm"},
	})
	if echoSt.Queued || echoSt.CircuitOpen || echoSt.SkippedReason != "self_deleted" {
		t.Fatalf("expected self_deleted echo suppression, got %+v", echoSt)
	}

	// 2. First Emby delete (slot 1/2) + immediate duplicate within 10s (must not consume slot 2!)
	st1 := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "e1", Type: "Movie", Path: "/media/jav/SSIS-001/SSIS-001.strm"},
	})
	if !st1.Queued {
		t.Fatalf("expected 1st delete queued, got %+v", st1)
	}
	dup1 := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "e1", Type: "Movie", Path: "/media/jav/SSIS-001/SSIS-001.strm"},
	})
	if dup1.Queued || dup1.SkippedReason != "duplicate" {
		t.Fatalf("expected duplicate dedup within 10s, got %+v", dup1)
	}

	// 3. Second Emby delete (slot 2/2)
	st2 := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "e2", Type: "Movie", Path: "/media/jav/SSIS-002/SSIS-002.strm"},
	})
	if !st2.Queued {
		t.Fatalf("expected 2nd delete queued, got %+v", st2)
	}

	// 4. Third Emby delete within 10 minutes -> circuit breaker trips!
	st3 := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "e3", Type: "Movie", Path: "/media/jav/SSIS-003/SSIS-003.strm"},
	})
	if st3.Queued || !st3.CircuitOpen || st3.SkippedReason != "circuit_open" {
		t.Fatalf("expected circuit_open on 3rd delete, got %+v", st3)
	}
	// Repeat 4th call within 10 min must still trip without spamming alerts.
	st4 := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "e4", Type: "Movie", Path: "/media/jav/SSIS-003/SSIS-003.strm"},
	})
	if st4.Queued || !st4.CircuitOpen || st4.SkippedReason != "circuit_open" {
		t.Fatalf("expected circuit_open on 4th delete, got %+v", st4)
	}

	eng.WaitBackground()

	if ms.exists(vid1) || ms.exists(vid2) {
		t.Fatalf("expected vid1 and vid2 deleted before circuit tripped")
	}
	if !ms.exists(vid3) {
		t.Fatalf("vid3 MUST remain untouched when circuit breaker is open")
	}
	if alertHits.Load() != 1 {
		t.Fatalf("expected exactly 1 rate-limited circuit breaker alert, got %d", alertHits.Load())
	}

	// 5. Advance clock past 10 minutes -> circuit recovers and vid3 deletes cleanly!
	nowMu.Lock()
	now = now.Add(11 * time.Minute)
	nowMu.Unlock()

	st5 := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "e3-after", Type: "Movie", Path: "/media/jav/SSIS-003/SSIS-003.strm"},
	})
	if !st5.Queued || st5.CircuitOpen {
		t.Fatalf("expected circuit recovered after 10m window, got %+v", st5)
	}
	eng.WaitBackground()
	if ms.exists(vid3) {
		t.Fatalf("expected vid3 deleted after circuit window elapsed")
	}
}

func TestPurgeMediaItemPreservesUnknownFilesAndMissingCloudDirIdempotent(t *testing.T) {
	ctx := context.Background()
	strmRoot := t.TempDir()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ms := newMockStorage(config.BackendCD2)
	ms.strictMissingDirs = true
	dir1 := ms.ensurePath("/115/JAV/KEEP-USER")
	vid1 := ms.addFile(dir1, "KEEP-USER.mp4", 1000, 100)
	poster1 := ms.addFile(dir1, "poster.jpg", 100, 100)
	userNote := ms.addFile(dir1, "notes.txt", 42, 100)

	cfg := newPurgeTestConfig(strmRoot, "")
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	item1 := &db.MediaItem{
		ItemKey:     "keep-user-1",
		CategoryID:  "jav",
		Number:      "KEEP-USER",
		TargetDir:   "/115/JAV/KEEP-USER",
		TargetDirID: dir1,
		FileSize:    1000,
	}
	if err := database.UpsertMediaItem(ctx, item1); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: item1.ID, Kind: "video", FileName: "KEEP-USER.mp4", FilePath: vid1, StorageFileID: vid1, Size: 1000}); err != nil {
		t.Fatal(err)
	}

	// Item 2 whose cloud directory is already missing.
	item2 := &db.MediaItem{
		ItemKey:     "missing-cloud-2",
		CategoryID:  "jav",
		Number:      "GONE-001",
		TargetDir:   "/115/JAV/GONE-001",
		TargetDirID: "/115/JAV/GONE-001",
		FileSize:    1000,
	}
	if err := database.UpsertMediaItem(ctx, item2); err != nil {
		t.Fatal(err)
	}
	localGone := filepath.Join(strmRoot, "JAV", "GONE-001")
	mustWriteFile(t, filepath.Join(localGone, "GONE-001.strm"), []byte("strm"))

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	// Item 1: unknown user file + non-empty cloud dir survive.
	res1, err := eng.PurgeMediaItem(ctx, item1.ID, PurgeMediaRequest{Confirm: true, DeleteLocalStrm: true})
	if err != nil {
		t.Fatalf("PurgeMediaItem item1: %v", err)
	}
	if res1.CloudDeletedFiles != 2 || res1.CloudDeletedDirs != 0 {
		t.Fatalf("unexpected item1 purge result: %+v", res1)
	}
	if ms.exists(vid1) || ms.exists(poster1) {
		t.Fatalf("expected tracked video and poster deleted")
	}
	if !ms.exists(userNote) || !ms.exists(dir1) {
		t.Fatalf("unknown user file and non-empty cloud dir MUST survive")
	}

	// Item 2: missing cloud dir warns and still cleans local STRM + DB idempotently.
	res2, err := eng.PurgeMediaItem(ctx, item2.ID, PurgeMediaRequest{Confirm: true, DeleteLocalStrm: true})
	if err != nil {
		t.Fatalf("PurgeMediaItem item2: %v", err)
	}
	if !res2.OK || res2.CloudDeletedFiles != 0 || res2.LocalDeletedFiles != 1 || len(res2.Warnings) == 0 {
		t.Fatalf("unexpected missing-cloud purge result: %+v", res2)
	}
	assertPathMissing(t, localGone)
	if _, err := database.GetMediaItem(ctx, item2.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected item2 deleted from DB")
	}
}

func TestEmbyDeletedWebhookStrmFallbackAndAmbiguousStem(t *testing.T) {
	ctx := context.Background()
	strmRoot := t.TempDir()
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ms := newMockStorage(config.BackendCD2)
	// Ambiguous folder: dup.mp4 and dup.mkv share the same stem "dup".
	ambDir := ms.ensurePath("/115/国产/歧义合集")
	ambMP4 := ms.addFile(ambDir, "dup.mp4", 1000, 100)
	ambMKV := ms.addFile(ambDir, "dup.mkv", 1000, 100)

	// History-only folder (no media_items row): unique stem video + sidecar.
	histDir := ms.ensurePath("/115/国产/仅历史目录")
	histVid := ms.addFile(histDir, "solo.mp4", 1000, 100)
	histPoster := ms.addFile(histDir, "poster.jpg", 100, 100)

	cfg := newPurgeTestConfig(strmRoot, "")
	cfg.Emby.PathMappings = nil // Force STRM output_root fallback reverse-mapping!
	cfg.Emby.WebhookDeleteEnabled = true
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	hist := &db.HistoryItem{
		DryRun:    false,
		MediaType: "cn",
		Action:    "ingested",
		TargetDir: "/115/国产/仅历史目录",
		KeptFiles: []string{"solo.mp4"},
	}
	if err := database.AppendReplacementHistory(ctx, hist); err != nil {
		t.Fatal(err)
	}

	localHistDir := filepath.Join(strmRoot, "国产", "仅历史目录")
	mustWriteFile(t, filepath.Join(localHistDir, "solo.strm"), []byte("1"))
	mustWriteFile(t, filepath.Join(localHistDir, "poster.jpg"), []byte("p"))

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	// 1. Ambiguous stem inside configured library -> refuses deletion, both files survive.
	stAmb := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "amb1", Type: "Movie", Path: filepath.Join(strmRoot, "国产", "歧义合集", "dup.strm")},
	})
	if !stAmb.Queued {
		t.Fatalf("expected STRM fallback mapping queued, got %+v", stAmb)
	}

	// 2. Unique stem with active history -> cleans cloud video, poster, empty dir, local STRM, marks history deleted_emby!
	stHist := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "hist1", Type: "Movie", Path: filepath.Join(strmRoot, "国产", "仅历史目录", "solo.strm")},
	})
	if !stHist.Queued {
		t.Fatalf("expected STRM fallback history delete queued, got %+v", stHist)
	}

	eng.WaitBackground()

	if !ms.exists(ambMP4) || !ms.exists(ambMKV) {
		t.Fatalf("ambiguous stem videos MUST both be preserved")
	}
	if ms.exists(histVid) || ms.exists(histPoster) || ms.exists(histDir) {
		t.Fatalf("expected history-backed solo video, sidecar, and empty dir deleted")
	}
	assertPathMissing(t, localHistDir)
	assertPathExists(t, filepath.Join(strmRoot, "国产"))
	if gh, err := database.GetHistory(ctx, hist.ID); err != nil || gh.Action != "deleted_emby" {
		t.Fatalf("expected history action=deleted_emby, got (%+v, %v)", gh, err)
	}
}

func TestPurgeAndEmbyDeleteSecurityAuditRegressions(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	database, err := db.Open(tmp)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	strmRoot := filepath.Join(tmp, "strm")

	ms := newMockStorage(config.BackendCD2)
	personalDir := ms.ensurePath("/Personal")
	personalVid := ms.addFile(personalDir, "private.mp4", 500, 100)

	cnDir := ms.ensurePath("/115/国产")
	customRec := ms.ensurePath("/115/国产/_custom_recycle")
	recSub := ms.ensurePath("/115/国产/_custom_recycle/old_work")
	recVid := ms.addFile(recSub, "old.mp4", 300, 100)

	unindexedSibDir := ms.ensurePath("/115/国产/半入库合集")
	idxVid := ms.addFile(unindexedSibDir, "01.mp4", 400, 100)
	unidxVid := ms.addFile(unindexedSibDir, "02.mp4", 400, 100)
	unidxSub := ms.addFile(unindexedSibDir, "02.zh.srt", 10, 100)
	sharedPoster := ms.addFile(unindexedSibDir, "poster.jpg", 20, 100)

	dotDir := ms.ensurePath("/115/国产/点号合集")
	dotV02 := ms.addFile(dotDir, "02.mp4", 300, 100)
	dotV021 := ms.addFile(dotDir, "02.1.mp4", 300, 100)
	dotSub02 := ms.addFile(dotDir, "02.chs.srt", 10, 100)
	dotSub021 := ms.addFile(dotDir, "02.1.srt", 10, 100)

	cfg := newPurgeTestConfig(strmRoot, "")
	cfg.Replacement.RecycleDir = "/115/国产/_custom_recycle"
	cfg.Emby.WebhookDeleteEnabled = true
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	scope := storageInstanceID(cfg, ms)

	// Seed item with ONLY 01.mp4 indexed while 02.mp4 is an unindexed live sibling video.
	semiItem := &db.MediaItem{
		CategoryID:   "cn",
		Title:        "半入库合集",
		TargetDir:    "/115/国产/半入库合集",
		TargetDirID:  unindexedSibDir,
		StorageScope: scope,
		FileSize:     400,
	}
	if err := database.UpsertMediaItem(ctx, semiItem); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertMediaFile(ctx, &db.MediaFile{
		MediaItemID:   semiItem.ID,
		FileKey:       "semi:01",
		Kind:          "video",
		FileName:      "01.mp4",
		FilePath:      "/115/国产/半入库合集/01.mp4",
		StorageFileID: idxVid,
		Size:          400,
	}); err != nil {
		t.Fatal(err)
	}
	localSemiDir := filepath.Join(strmRoot, "国产", "半入库合集")
	mustWriteFile(t, filepath.Join(localSemiDir, "01.strm"), []byte("1"))
	mustWriteFile(t, filepath.Join(localSemiDir, "02.strm"), []byte("2"))
	mustWriteFile(t, filepath.Join(localSemiDir, "poster.jpg"), []byte("p"))

	// Seed dotted sibling videos item (02.mp4 & 02.1.mp4).
	dotItem := &db.MediaItem{
		CategoryID:   "cn",
		Title:        "点号合集",
		TargetDir:    "/115/国产/点号合集",
		TargetDirID:  dotDir,
		StorageScope: scope,
		FileSize:     600,
	}
	if err := database.UpsertMediaItem(ctx, dotItem); err != nil {
		t.Fatal(err)
	}
	for _, f := range []db.MediaFile{
		{MediaItemID: dotItem.ID, FileKey: "dot:02", Kind: "video", FileName: "02.mp4", FilePath: "/115/国产/点号合集/02.mp4", StorageFileID: dotV02, Size: 300},
		{MediaItemID: dotItem.ID, FileKey: "dot:02.1", Kind: "video", FileName: "02.1.mp4", FilePath: "/115/国产/点号合集/02.1.mp4", StorageFileID: dotV021, Size: 300},
		{MediaItemID: dotItem.ID, FileKey: "dot:sub:02", Kind: "subtitle", FileName: "02.chs.srt", FilePath: "/115/国产/点号合集/02.chs.srt", StorageFileID: dotSub02, Size: 10},
		{MediaItemID: dotItem.ID, FileKey: "dot:sub:02.1", Kind: "subtitle", FileName: "02.1.srt", FilePath: "/115/国产/点号合集/02.1.srt", StorageFileID: dotSub021, Size: 10},
	} {
		fc := f
		if err := database.UpsertMediaFile(ctx, &fc); err != nil {
			t.Fatal(err)
		}
	}
	localDotDir := filepath.Join(strmRoot, "国产", "点号合集")
	mustWriteFile(t, filepath.Join(localDotDir, "02.strm"), []byte("2"))
	mustWriteFile(t, filepath.Join(localDotDir, "02.1.strm"), []byte("21"))
	mustWriteFile(t, filepath.Join(localDotDir, "02.chs.srt"), []byte("s2"))
	mustWriteFile(t, filepath.Join(localDotDir, "02.1.srt"), []byte("s21"))

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithOpDelayOverride(0, 0),
	)

	// 1. Critical #1: Traversal payloads MUST be rejected before reverse mapping or deletion!
	for _, evilPath := range []string{
		"/media/strm/国产/../../Personal/private.mp4",
		filepath.Join(strmRoot, "国产") + "/../../Personal/private.mp4",
		"/media/strm/国产/./private.mp4",
		"/media/strm/国产/foo\x00/private.mp4",
	} {
		st := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
			Event: "library.deleted",
			Item:  &emby.WebhookItem{ID: "evil", Type: "Movie", Path: evilPath},
		})
		if st.Queued || st.SkippedReason != "unmapped_path" {
			t.Fatalf("traversal path %q MUST be rejected as unmapped_path, got %+v", evilPath, st)
		}
	}
	if !ms.exists(personalVid) {
		t.Fatalf("file outside library MUST remain untouched after traversal attempt")
	}

	// 2. Medium #3: Custom cfg.Replacement.RecycleDir subpaths MUST be protected!
	stRec := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "rec1", Type: "Movie", Path: "/media/strm/国产/_custom_recycle/old_work/old.strm"},
	})
	if stRec.Queued || stRec.SkippedReason != "protected_root" {
		t.Fatalf("custom recycle subpath MUST be rejected as protected_root, got %+v", stRec)
	}
	if !ms.exists(recVid) || !ms.exists(customRec) || !ms.exists(cnDir) {
		t.Fatalf("custom recycle bin files MUST remain untouched")
	}

	// 3. Medium #4: Purging semiItem with unindexed sibling 02.mp4 MUST preserve 02.mp4, 02.zh.srt, poster.jpg, and local 02.strm!
	if _, err := eng.PurgeMediaItem(ctx, semiItem.ID, PurgeMediaRequest{
		Confirm:         true,
		DeleteLocalStrm: true,
		NotifyEmby:      false,
	}); err != nil {
		t.Fatalf("PurgeMediaItem(semiItem) error: %v", err)
	}
	if ms.exists(idxVid) {
		t.Fatalf("indexed 01.mp4 should be deleted")
	}
	if !ms.exists(unidxVid) || !ms.exists(unidxSub) || !ms.exists(sharedPoster) || !ms.exists(unindexedSibDir) {
		t.Fatalf("unindexed sibling video 02.mp4, its subtitle, shared poster, and dir MUST be preserved")
	}
	assertPathMissing(t, filepath.Join(localSemiDir, "01.strm"))
	assertPathExists(t, filepath.Join(localSemiDir, "02.strm"))
	assertPathExists(t, filepath.Join(localSemiDir, "poster.jpg"))

	// 4. Low #7: Deleting 02.strm when sibling 02.1.mp4 exists MUST preserve 02.1.srt (cloud, local, and DB)!
	stDot := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "dot02", Type: "Video", Path: "/media/strm/国产/点号合集/02.strm"},
	})
	if !stDot.Queued {
		t.Fatalf("expected dot02 delete queued, got %+v", stDot)
	}
	eng.WaitBackground()

	if ms.exists(dotV02) || ms.exists(dotSub02) {
		t.Fatalf("02.mp4 and 02.chs.srt should be deleted")
	}
	if !ms.exists(dotV021) || !ms.exists(dotSub021) {
		t.Fatalf("sibling 02.1.mp4 and 02.1.srt MUST be preserved on cloud")
	}
	assertPathMissing(t, filepath.Join(localDotDir, "02.strm"))
	assertPathMissing(t, filepath.Join(localDotDir, "02.chs.srt"))
	assertPathExists(t, filepath.Join(localDotDir, "02.1.strm"))
	assertPathExists(t, filepath.Join(localDotDir, "02.1.srt"))

	remDotFiles, err := database.ListMediaFiles(ctx, dotItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundSub021 := false
	for _, f := range remDotFiles {
		if f.FileName == "02.1.srt" {
			foundSub021 = true
		}
		if f.FileName == "02.mp4" || f.FileName == "02.chs.srt" {
			t.Fatalf("02.mp4 / 02.chs.srt should be removed from DB, still found %s", f.FileName)
		}
	}
	if !foundSub021 {
		t.Fatalf("sibling 02.1.srt MUST remain in DB media_files")
	}

	// 5. CD2 virtual search folders ([Search]*) MUST be rejected by Emby delete webhook.
	stSearch := eng.HandleEmbyDeletedWebhook(ctx, cfg, &emby.WebhookEvent{
		Event: "library.deleted",
		Item:  &emby.WebhookItem{ID: "search352", Type: "Movie", Path: "/media/strm/国产/[Search]352/SSIS-352/SSIS-352.strm"},
	})
	if stSearch.Queued || stSearch.SkippedReason != "virtual_search_path" {
		t.Fatalf("virtual search path MUST be rejected as virtual_search_path, got %+v", stSearch)
	}
}
