package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type blockingListStorage struct {
	*mockStorage
	entered chan struct{}
}

func (b *blockingListStorage) ListDir(ctx context.Context, dirID string) ([]storage.Entry, error) {
	select {
	case b.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestMaintenanceTaskStatusBusyErrorAndStrmCancel(t *testing.T) {
	ctx := t.Context()
	database := newTestDB(t)
	baseMS := newMockStorage(config.BackendCD2)
	baseMS.ensurePath("/inbox/cn")
	baseMS.ensurePath("/library/cn")

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.CnInbox = "/inbox/cn"
	cfg.CnLibrary = "/library/cn"
	cfg.Strm = config.StrmConfig{
		Enabled:         true,
		OutputRoot:      t.TempDir(),
		LayoutMode:      config.StrmLayoutPreserveCategory,
		ContentMode:     config.StrmContentKuraKeep302,
		PlaybackBaseURL: "http://127.0.0.1:18218",
		PlaybackMode:    config.StrmPlaybackRedirect,
		SignSecret:      "secret-1234567890abcdef",
		ScheduleEnabled: true,
		ScheduleMinutes: 10,
		ScheduleSource:  config.StrmScheduleSourceStorage,
	}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	blk := &blockingListStorage{
		mockStorage: baseMS,
		entered:     make(chan struct{}, 1),
	}
	now := time.Unix(1735000000, 0)
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return blk, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	// 1. Start a blocking STRM sync in background.
	syncErrCh := make(chan error, 1)
	go func() {
		_, err := eng.SyncStrm(ctx, StrmSyncRequest{Source: "storage"})
		syncErrCh <- err
	}()

	select {
	case <-blk.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SyncStrm to enter ListDir")
	}

	// 2. SystemStatus must expose running=true, phase="strm_sync", active_task="STRM 同步", cancellable=true.
	st := eng.Status()
	if !st.Running || st.Phase != "strm_sync" || st.ActiveTask != "STRM 同步" || !st.Cancellable {
		t.Fatalf("unexpected status during SyncStrm: %+v", st)
	}

	// 3. StartRun & WithMaintenanceLock must preserve sentinel errors AND include the active task label.
	if _, err := eng.StartRun(nil, "manual"); !errors.Is(err, ErrAlreadyRunning) || !strings.Contains(err.Error(), "STRM 同步") {
		t.Fatalf("StartRun busy error = %v, want ErrAlreadyRunning mentioning STRM 同步", err)
	}
	if err := eng.WithMaintenanceLock(func() error { return nil }); !errors.Is(err, ErrMaintenanceBusy) || !strings.Contains(err.Error(), "STRM 同步") {
		t.Fatalf("WithMaintenanceLock busy error = %v, want ErrMaintenanceBusy mentioning STRM 同步", err)
	}

	// 4. CancelCurrentRun must cancel SyncStrm gracefully and release the lock cleanly.
	if !eng.CancelCurrentRun() {
		t.Fatal("expected CancelCurrentRun() = true while cancellable STRM sync is active")
	}

	select {
	case syncErr := <-syncErrCh:
		if !errors.Is(syncErr, context.Canceled) {
			t.Fatalf("SyncStrm after cancel = %v, want context.Canceled", syncErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SyncStrm to exit after cancel")
	}

	idleSt := eng.Status()
	if idleSt.Running || idleSt.Phase != "idle" || idleSt.ActiveTask != "" || idleSt.Cancellable {
		t.Fatalf("expected clean idle status after SyncStrm cancel, got %+v", idleSt)
	}

	// 5. Non-cancellable WithMaintenanceLock exposes cancellable=false and ignores CancelCurrentRun.
	locked := make(chan struct{})
	release := make(chan struct{})
	lockDone := make(chan error, 1)
	go func() {
		lockDone <- eng.WithMaintenanceLock(func() error {
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	maintSt := eng.Status()
	if !maintSt.Running || maintSt.Phase != "maintenance" || maintSt.ActiveTask != "后台维护" || maintSt.Cancellable {
		t.Fatalf("unexpected status during non-cancellable maintenance: %+v", maintSt)
	}
	if eng.CancelCurrentRun() {
		t.Fatal("expected CancelCurrentRun() = false during non-cancellable maintenance")
	}
	close(release)
	if err := <-lockDone; err != nil {
		t.Fatalf("WithMaintenanceLock error = %v", err)
	}

	// 6. Cancelling scheduled STRM sync sets cooldown so an immediate retry does not re-enter ListDir.
	blk2 := &blockingListStorage{
		mockStorage: baseMS,
		entered:     make(chan struct{}, 2),
	}
	eng.storageFactory = func(config.AppConfig) (storage.Client, error) { return blk2, nil }
	schedDone := make(chan struct{})
	go func() {
		defer close(schedDone)
		eng.maybeRunScheduledStrmSync(ctx)
	}()
	select {
	case <-blk2.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for scheduled STRM sync to start")
	}
	if !eng.CancelCurrentRun() {
		t.Fatal("expected CancelCurrentRun() = true for scheduled STRM sync")
	}
	select {
	case <-schedDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for scheduled STRM sync to stop")
	}

	// Immediate re-invocation within cooldown window must skip without calling ListDir again.
	eng.maybeRunScheduledStrmSync(ctx)
	select {
	case <-blk2.entered:
		t.Fatal("expected scheduled STRM sync to respect cooldown after manual cancel")
	default:
	}
}

func TestScheduledStrmSyncIndexAndScopedStorage(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	strmRoot := filepath.Join(t.TempDir(), "strm")

	ms := newMockStorage(config.BackendCD2)
	javLib := ms.ensurePath("/library/jav")
	actressA := ms.addDir(javLib, "ActressA", 100)
	workA := ms.addDir(actressA, "SSIS-001", 101)
	ms.addFile(workA, "SSIS-001.mp4", 200<<20, 102)
	actressB := ms.addDir(javLib, "ActressB", 103)
	workB := ms.addDir(actressB, "SSIS-002", 104)
	ms.addFile(workB, "SSIS-002.mp4", 200<<20, 105)
	cnLib := ms.ensurePath("/library/cn")
	cnWork := ms.addDir(cnLib, "CN-001", 106)
	ms.addFile(cnWork, "CN-001.mp4", 200<<20, 107)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.JavLibrary = "/library/jav"
	cfg.CnLibrary = "/library/cn"
	cfg.Categories = []config.CategoryConfig{
		{ID: "jav", Name: "日区", Enabled: true, LibraryDir: "/library/jav"},
		{ID: "cn", Name: "国产", Enabled: true, LibraryDir: "/library/cn"},
	}
	cfg.Strm = config.StrmConfig{
		Enabled:         true,
		OutputRoot:      strmRoot,
		LayoutMode:      config.StrmLayoutPreserveCategory,
		ContentMode:     config.StrmContentKuraKeep302,
		PlaybackBaseURL: "http://127.0.0.1:18218",
		PlaybackMode:    config.StrmPlaybackRedirect,
		SignSecret:      "secret-1234567890abcdef",
		ScheduleEnabled: true,
		ScheduleMinutes: 10,
		ScheduleSource:  config.StrmScheduleSourceIndex,
	}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	// Seed one indexed media item for SSIS-001 so index mode can materialize its .strm with 0 cloud requests.
	item := &db.MediaItem{
		ItemKey:      "sched:index:ssis-001",
		CategoryID:   "jav",
		Number:       "SSIS-001",
		Title:        "SSIS-001",
		TargetDir:    "/library/jav/ActressA/SSIS-001",
		StorageScope: storageInstanceID(cfg, ms),
	}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertMediaFile(ctx, &db.MediaFile{
		MediaItemID:   item.ID,
		FileKey:       "sched:index:ssis-001:video",
		Kind:          "video",
		FileName:      "SSIS-001.mp4",
		FilePath:      "/library/jav/ActressA/SSIS-001/SSIS-001.mp4",
		StorageFileID: "/library/jav/ActressA/SSIS-001/SSIS-001.mp4",
		Size:          200 << 20,
		Mtime:         102,
	}); err != nil {
		t.Fatal(err)
	}

	cloudFactoryCalls := 0
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) {
			cloudFactoryCalls++
			return ms, nil
		}),
		WithOpDelayOverride(0, 0),
	)

	// 1. Index mode must create SSIS-001.strm with 0 cloud storage client invocations.
	eng.maybeRunScheduledStrmSync(ctx)
	if cloudFactoryCalls != 0 {
		t.Fatalf("expected 0 cloud client calls in index schedule mode, got %d", cloudFactoryCalls)
	}
	wantA := filepath.Join(strmRoot, "jav", "ActressA", "SSIS-001", "SSIS-001.strm")
	if _, err := os.Stat(wantA); err != nil {
		t.Fatalf("expected index mode to generate %s: %v", wantA, err)
	}

	// 2. Storage mode scoped to /library/jav/ActressB must ONLY generate ActressB's STRM and skip /library/cn.
	cfg.Strm.ScheduleSource = config.StrmScheduleSourceStorage
	cfg.Strm.ScheduleTargetDir = "/library/jav/ActressB"
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	_ = database.SetKV(ctx, kvStrmSchedLastAt, "1")
	eng.maybeRunScheduledStrmSync(ctx)
	if cloudFactoryCalls != 1 {
		t.Fatalf("expected 1 cloud client call in storage schedule mode, got %d", cloudFactoryCalls)
	}
	wantB := filepath.Join(strmRoot, "jav", "ActressB", "SSIS-002", "SSIS-002.strm")
	if _, err := os.Stat(wantB); err != nil {
		t.Fatalf("expected scoped storage mode to generate %s: %v", wantB, err)
	}
	unwantedCN := filepath.Join(strmRoot, "cn", "CN-001", "CN-001.strm")
	if _, err := os.Stat(unwantedCN); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected scoped storage mode to skip /library/cn, stat err=%v", err)
	}
}
