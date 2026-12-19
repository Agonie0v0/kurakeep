//go:build !windows

package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
)

func TestR3StrmRejectsFIFONamedPipe(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	cfg, err := d.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = libRoot
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(libRoot, "FIFO-001")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	fifoPath := filepath.Join(dir, "pipe.mp4")
	if err := syscall.Mkfifo(fifoPath, 0o644); err != nil {
		t.Skipf("mkfifo unsupported in this environment: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "FIFO-001.strm"), []byte(fifoPath+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := New(d, covSvc, nil, Options{DataDir: dataDir, LoadConfig: d.LoadConfig})
	root, err := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	items, _, err := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if err != nil || len(items) != 1 {
		t.Fatalf("ListItems = (%+v, %v)", items, err)
	}
	if _, err := svc.ResolveStream(ctx, items[0].ID, "feature", false); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("ResolveStream(FIFO) = %v, want ErrInvalidArgument", err)
	}
}
