package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestSyncCategoryWatchedRoots_AndPreservesManualRoots(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d, covSvc, dataDir, libRoot := setupTestEnv(t)
	javWatched := filepath.Join(libRoot, "jav-watched")
	manualDir := filepath.Join(libRoot, "manual-watched")
	if err := os.MkdirAll(filepath.Join(javWatched, "WorkA"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(manualDir, "WorkB"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(javWatched, "WorkA", "SSIS-001.mp4"), []byte("video-a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manualDir, "WorkB", "ABP-200.mp4"), []byte("video-b"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = libRoot
	for i := range cfg.Categories {
		switch cfg.Categories[i].ID {
		case "jav":
			cfg.Categories[i].Enabled = true
			cfg.Categories[i].LibraryDir = "/jav-watched"
			cfg.Categories[i].WatchEnabled = true
			cfg.Categories[i].WatchIntervalSec = 10
		case "cn":
			cfg.Categories[i].Enabled = true
			cfg.Categories[i].LibraryDir = "/manual-watched"
			cfg.Categories[i].WatchEnabled = false
		}
	}
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	svc := New(d, covSvc, nil, Options{
		DataDir:    dataDir,
		LoadConfig: d.LoadConfig,
		Now:        func() time.Time { return time.Unix(1736000000, 0) },
	})

	// Seed a manually-enabled root whose category has WatchEnabled=false.
	manualRoot, err := svc.AddRoot(ctx, RootInput{
		Name:             "Manual Root",
		CategoryID:       "cn",
		Backend:          config.BackendLocal,
		RootKind:         "library",
		RootPath:         "/manual-watched",
		WatchEnabled:     true,
		WatchIntervalSec: 30,
	})
	if err != nil {
		t.Fatal(err)
	}

	svc.pollWatchedRoots(ctx)

	roots, err := svc.ListRoots(ctx, "", config.BackendLocal)
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 2 {
		t.Fatalf("expected 2 roots (manual + category watch), got %d: %+v", len(roots), roots)
	}
	var syncedRoot *db.LibraryRoot
	var keptManual *db.LibraryRoot
	for i := range roots {
		switch cleanSlash(roots[i].RootPath) {
		case "/jav-watched":
			syncedRoot = &roots[i]
		case "/manual-watched":
			keptManual = &roots[i]
		}
	}
	if syncedRoot == nil || !syncedRoot.WatchEnabled || syncedRoot.WatchIntervalSec != 10 {
		t.Fatalf("category watched root not synced properly: %+v", syncedRoot)
	}
	if keptManual == nil || keptManual.ID != manualRoot.ID || !keptManual.WatchEnabled {
		t.Fatalf("manual watched root must NOT be disabled when cat.WatchEnabled=false: %+v", keptManual)
	}

	items, cnt, err := svc.ListItems(ctx, db.MediaFilter{RootID: syncedRoot.ID})
	if err != nil || cnt != 1 || len(items) != 1 {
		t.Fatalf("expected synced category root to be scanned (1 item), got items=%+v cnt=%d err=%v", items, cnt, err)
	}
}

func TestCloudWatchIntervalFloorAndIsBusy(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	var mu sync.Mutex
	curTime := time.Unix(1736000000, 0)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return curTime
	}

	var listCalls atomic.Int32
	fakeCloud := &fakeCloudWatchClient{
		backend:   config.Backend115,
		listCalls: &listCalls,
	}

	svc := New(d, covSvc, func(cfg config.AppConfig) (storage.Client, error) {
		if cfg.Backend == config.Backend115 || cfg.Backend == config.BackendCD2 {
			return fakeCloud, nil
		}
		return storage.NewClientFromConfig(cfg)
	}, Options{
		DataDir:    dataDir,
		LoadConfig: d.LoadConfig,
		Now:        nowFn,
	})

	// 1. AddRoot & UpdateRoot enforce >= 1800s for 115 and cd2 backends.
	r115, err := svc.AddRoot(ctx, RootInput{
		Name:             "115 Lib",
		CategoryID:       "jav",
		Backend:          config.Backend115,
		RootPath:         "123456",
		WatchEnabled:     true,
		WatchIntervalSec: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r115.WatchIntervalSec != minCloudWatchIntervalSec {
		t.Fatalf("AddRoot(115) WatchIntervalSec = %d, want %d", r115.WatchIntervalSec, minCloudWatchIntervalSec)
	}
	rCD2, err := svc.AddRoot(ctx, RootInput{
		Name:             "CD2 Lib",
		CategoryID:       "cn",
		Backend:          config.BackendCD2,
		RootPath:         "/115/cn",
		WatchEnabled:     true,
		WatchIntervalSec: 120,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rCD2.WatchIntervalSec != minCloudWatchIntervalSec {
		t.Fatalf("AddRoot(cd2) WatchIntervalSec = %d, want %d", rCD2.WatchIntervalSec, minCloudWatchIntervalSec)
	}
	upd, err := svc.UpdateRoot(ctx, r115.ID, RootInput{
		WatchEnabled:     true,
		WatchIntervalSec: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if upd.WatchIntervalSec != minCloudWatchIntervalSec {
		t.Fatalf("UpdateRoot(115) WatchIntervalSec = %d, want %d", upd.WatchIntervalSec, minCloudWatchIntervalSec)
	}

	// 2. Even if an old DB row holds WatchIntervalSec=60 for 115, pollWatchedRoots still enforces 1800s.
	_ = d.DeleteLibraryRoot(ctx, rCD2.ID, false)
	r115.WatchIntervalSec = 60
	r115.StorageScope = "115:999"
	if err := d.UpsertLibraryRoot(ctx, r115); err != nil {
		t.Fatal(err)
	}

	// Initial poll triggers 1st scan.
	svc.pollWatchedRoots(ctx)
	firstCalls := listCalls.Load()
	if firstCalls == 0 {
		t.Fatal("expected initial poll to scan 115 root")
	}

	// Advancing by 600s (< 1800s) MUST NOT re-scan even though DB row had 60s.
	mu.Lock()
	curTime = curTime.Add(600 * time.Second)
	mu.Unlock()
	svc.pollWatchedRoots(ctx)
	if listCalls.Load() != firstCalls {
		t.Fatalf("cloud root was scanned after only 600s (calls %d -> %d)", firstCalls, listCalls.Load())
	}

	// Advancing past 1800s triggers the next scheduled scan.
	mu.Lock()
	curTime = curTime.Add(1205 * time.Second)
	mu.Unlock()
	svc.pollWatchedRoots(ctx)
	if listCalls.Load() <= firstCalls {
		t.Fatalf("expected cloud root to re-scan after 1805s, calls stayed %d", listCalls.Load())
	}

	// 3. IsBusy reports scan reservations and backfill runs accurately.
	if svc.IsBusy() {
		t.Fatal("expected IsBusy() == false when idle")
	}
	release, err := svc.reserveRoot(r115.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !svc.IsBusy() {
		t.Fatal("expected IsBusy() == true while root is reserved/scanning")
	}
	release()
	if svc.IsBusy() {
		t.Fatal("expected IsBusy() == false after root reservation released")
	}

	svc.backfillMu.Lock()
	svc.backfill.Running = true
	svc.backfillMu.Unlock()
	if !svc.IsBusy() {
		t.Fatal("expected IsBusy() == true while backfill is running")
	}
	svc.backfillMu.Lock()
	svc.backfill.Running = false
	svc.backfillMu.Unlock()
	if svc.IsBusy() {
		t.Fatal("expected IsBusy() == false after backfill finishes")
	}
	_ = libRoot
}

type fakeCloudWatchClient struct {
	backend   string
	listCalls *atomic.Int32
}

func (f *fakeCloudWatchClient) BackendName() string                                        { return f.backend }
func (f *fakeCloudWatchClient) StorageInstanceID() string                                  { return "115:999" }
func (f *fakeCloudWatchClient) TestConnection(context.Context) error                       { return nil }
func (f *fakeCloudWatchClient) ResolveDir(_ context.Context, ref string) (string, error)   { return ref, nil }
func (f *fakeCloudWatchClient) ListDir(context.Context, string) ([]storage.Entry, error)   { f.listCalls.Add(1); return nil, nil }
func (f *fakeCloudWatchClient) Mkdir(context.Context, string, string, *storage.Pacer) (string, error) { return "", nil }
func (f *fakeCloudWatchClient) Rename(context.Context, string, string, *storage.Pacer) error { return nil }
func (f *fakeCloudWatchClient) Move(context.Context, string, string, *storage.Pacer) error   { return nil }
func (f *fakeCloudWatchClient) Delete(context.Context, []string, *storage.Pacer, string) error { return nil }

func TestScanSkipsFullSHA256OnCloudFUSEMount(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	movieDir := filepath.Join(libRoot, "SSIS-555")
	if err := os.MkdirAll(movieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(movieDir, "SSIS-555.mp4"), []byte("pretend-large-cloud-fuse-video"), 0o644); err != nil {
		t.Fatal(err)
	}

	origClientFn := isCloudFUSEClientFn
	isCloudFUSEClientFn = func(c storage.Client) bool { return true }
	t.Cleanup(func() { isCloudFUSEClientFn = origClientFn })

	svc := New(d, covSvc, nil, Options{DataDir: dataDir, LoadConfig: d.LoadConfig})
	root, err := svc.AddRoot(ctx, RootInput{
		Name:       "FUSE Local",
		CategoryID: "jav",
		Backend:    config.BackendLocal,
		RootPath:   libRoot,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.ScanRoot(ctx, root.ID)
	if err != nil || res.CreatedItems != 1 || len(res.Errors) != 0 {
		t.Fatalf("ScanRoot on FUSE mount failed: res=%+v err=%v", res, err)
	}
	items, _, err := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if err != nil || len(items) != 1 {
		t.Fatalf("ListItems: %+v err=%v", items, err)
	}
	files, err := d.ListMediaFiles(ctx, items[0].ID)
	if err != nil || len(files) != 1 {
		t.Fatalf("ListMediaFiles: %+v err=%v", files, err)
	}
	if files[0].Fingerprint != "" {
		t.Fatalf("expected empty Fingerprint (no full-file SHA256 download) on FUSE mount, got %q", files[0].Fingerprint)
	}
}

func TestPlaybackFFmpegHardeningStrmAndBatchProbeCap(t *testing.T) {
	ctx := context.Background()

	// 1. BuildFFmpegPipeArgs security flags for local and remote sources.
	localArgs, err := BuildFFmpegPipeArgs(&storage.DownloadSource{LocalPath: "/movies/a.mp4"}, true, 0)
	if err != nil {
		t.Fatalf("BuildFFmpegPipeArgs(local) err = %v", err)
	}
	if !slices.Contains(localArgs, "-nostdin") {
		t.Fatalf("local FFmpeg args missing -nostdin: %v", localArgs)
	}
	assertFlagPair(t, localArgs, "-protocol_whitelist", "file,pipe")
	assertFlagPair(t, localArgs, "-threads", "2")

	remoteArgs, err := BuildFFmpegPipeArgs(&storage.DownloadSource{URL: "https://cdn.example.com/v.mp4"}, false, 10)
	if err != nil {
		t.Fatalf("BuildFFmpegPipeArgs(remote) err = %v", err)
	}
	if !slices.Contains(remoteArgs, "-nostdin") {
		t.Fatalf("remote FFmpeg args missing -nostdin: %v", remoteArgs)
	}
	assertFlagPair(t, remoteArgs, "-protocol_whitelist", "http,https,tcp,tls,crypto,pipe")
	assertFlagPair(t, remoteArgs, "-threads", "2")

	// 2. ResolveStream on local .strm files: valid HTTP/HTTPS URL resolves cleanly; invalid/empty fails explicitly.
	d, covSvc, dataDir, libRoot := setupTestEnv(t)
	okDir := filepath.Join(libRoot, "STRM-001")
	badDir := filepath.Join(libRoot, "STRM-002")
	emptyDir := filepath.Join(libRoot, "STRM-003")
	for _, dir := range []string{okDir, badDir, emptyDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(okDir, "STRM-001.strm"), []byte("https://stream.example.com/play/movie.mkv\n"), 0o644)
	_ = os.WriteFile(filepath.Join(badDir, "STRM-002.strm"), []byte("file:///etc/passwd\n"), 0o644)
	_ = os.WriteFile(filepath.Join(emptyDir, "STRM-003.strm"), []byte("   \n\t\n"), 0o644)

	var probeCalls atomic.Int32
	svc := New(d, covSvc, nil, Options{
		DataDir:    dataDir,
		LoadConfig: d.LoadConfig,
		Prober: fakeProber{fn: func(*storage.DownloadSource) (*cover.MediaProbeInfo, error) {
			probeCalls.Add(1)
			return &cover.MediaProbeInfo{Width: 1920, Height: 1080, Codec: "h264", Duration: 100, Bitrate: 5_000_000}, nil
		}},
	})
	root, err := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	items, _, err := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if err != nil || len(items) != 3 {
		t.Fatalf("expected 3 strm items, got len=%d err=%v", len(items), err)
	}
	byNum := map[string]int64{}
	for _, it := range items {
		byNum[it.Number] = it.ID
	}

	okStream, err := svc.ResolveStream(ctx, byNum["STRM-001"], "feature", false)
	if err != nil {
		t.Fatalf("ResolveStream(valid .strm) err = %v", err)
	}
	if okStream.DownloadSource.LocalPath != "" || okStream.DownloadSource.URL != "https://stream.example.com/play/movie.mkv" {
		t.Fatalf("unexpected resolved .strm DownloadSource: %+v", okStream.DownloadSource)
	}
	if okStream.Size != 0 || okStream.ContentType != "video/x-matroska" {
		t.Fatalf("unexpected resolved .strm metadata: size=%d ct=%q", okStream.Size, okStream.ContentType)
	}

	okTranscode, err := svc.ResolveStream(ctx, byNum["STRM-001"], "feature", true)
	if err != nil {
		t.Fatalf("ResolveStream(valid .strm transcode) err = %v", err)
	}
	assertFlagPair(t, okTranscode.FFmpegArgs, "-protocol_whitelist", "http,https,tcp,tls,crypto,pipe")

	for _, badNum := range []string{"STRM-002", "STRM-003"} {
		if st, err := svc.ResolveStream(ctx, byNum[badNum], "feature", false); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("ResolveStream(%s) expected ErrInvalidArgument, got st=%+v err=%v", badNum, st, err)
		}
		if st, err := svc.ResolveStream(ctx, byNum[badNum], "feature", true); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("ResolveStream(%s transcode) expected ErrInvalidArgument, got st=%+v err=%v", badNum, st, err)
		}
	}

	// 3. BatchProbe rejects > MaxBatchProbeItems (50) immediately without invoking Prober.
	tooMany := make([]int64, MaxBatchProbeItems+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	if res, err := svc.BatchProbe(ctx, tooMany); !errors.Is(err, ErrInvalidArgument) || res != nil || !strings.Contains(err.Error(), "50") {
		t.Fatalf("BatchProbe(51) = (%+v, %v), want ErrInvalidArgument mentioning cap 50", res, err)
	}
	if probeCalls.Load() != 0 {
		t.Fatalf("Prober should not be invoked when BatchProbe exceeds cap, got %d calls", probeCalls.Load())
	}
}

func assertFlagPair(t *testing.T, args []string, flag, wantVal string) {
	t.Helper()
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == wantVal {
			return
		}
	}
	t.Fatalf("expected %s %s in args %v", flag, wantVal, args)
}
