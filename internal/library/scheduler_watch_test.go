package library

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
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
