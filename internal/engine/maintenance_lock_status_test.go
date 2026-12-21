package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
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
