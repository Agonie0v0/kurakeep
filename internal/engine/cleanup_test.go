package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func (m *mockStorage) DeleteEmptyDir(ctx context.Context, id string, pacer *storage.Pacer, what string) error {
	return m.deleteOne(ctx, id, pacer, what, true)
}
func (m *mockStorage) DeleteFile(ctx context.Context, id string, pacer *storage.Pacer, what string) error {
	return m.deleteOne(ctx, id, pacer, what, false)
}
func (m *mockStorage) deleteOne(ctx context.Context, id string, pacer *storage.Pacer, what string, dir bool) error {
	if err := pacer.Act(ctx, what); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if pacer != nil && pacer.DryRun {
		return nil
	}
	n := m.nodes[id]
	if n == nil {
		return os.ErrNotExist
	}
	if n.isDir != dir {
		return errors.New("unexpected type")
	}
	for _, child := range m.nodes {
		if child.parentID == id {
			return storage.ErrDirNotEmpty
		}
	}
	delete(m.nodes, id)
	m.deleteCalls = append(m.deleteCalls, []string{id})
	return nil
}

func TestCleanupDuringPacing(t *testing.T) {
	ctx := context.Background()
	for _, scenario := range []string{"arrival", "replacement", "unsupported"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			lc, err := storage.NewLocalClient(root)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, "input"), 0755); err != nil {
				t.Fatal(err)
			}
			if scenario == "unsupported" {
				wrapper := struct{ storage.Client }{lc}
				if err := deleteEmptySourceDirs(ctx, wrapper, nil, "/input", nil, true, 0); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(root, "input")); err != nil {
					t.Fatal(err)
				}
				return
			}
			target := filepath.Join(root, "input", "arriving.mp4")
			if scenario == "replacement" {
				if err := os.WriteFile(target, []byte("original"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			files, err := lc.ListDir(ctx, "/input")
			if err != nil {
				t.Fatal(err)
			}
			cleanup := prepareSourceCleanup(ctx, lc, files)
			pacer := &storage.Pacer{OnOp: func(_, _ int, _ string, _ bool) {
				if err := os.WriteFile(target, []byte("replaced"), 0644); err != nil {
					t.Fatal(err)
				}
			}}
			err = cleanup.execute(ctx, lc, pacer, "/input", nil, true, "cleanup")
			if (err != nil) != (scenario == "replacement") {
				t.Fatalf("cleanup = %v", err)
			}
			if data, err := os.ReadFile(target); err != nil || string(data) != "replaced" {
				t.Fatalf("arrival lost: %q, %v", data, err)
			}
		})
	}
}

type splitMoveClient struct {
	*storage.LocalClient
	afterFirstMove func()
}

func (c *splitMoveClient) Move(ctx context.Context, id, target string, pacer *storage.Pacer) error {
	if err := c.LocalClient.Move(ctx, id, target, pacer); err != nil {
		return err
	}
	if c.afterFirstMove != nil {
		c.afterFirstMove()
		c.afterFirstMove = nil
	}
	return nil
}

func TestV203SplitCleanupRejectsSameSizeSameTimeReplacement(t *testing.T) {
	ctx := t.Context()
	cfg := config.DefaultConfig()
	cfg.Backend, cfg.LocalRoot = config.BackendLocal, t.TempDir()
	cfg.CnInbox, cfg.CnLibrary = "/inbox", "/library"
	cfg.Cover.Enabled, cfg.Engine.DryRun, cfg.Engine.MinVideoMB = false, false, 1
	if err := os.Mkdir(v202OSPath(cfg.LocalRoot, cfg.CnLibrary), 0755); err != nil {
		t.Fatal(err)
	}
	const pack = "/inbox/国产合集打包/"
	stamp := time.Unix(1700000000, 0)
	for _, name := range []string{"第一部作品.mp4", "第二部作品.mp4"} {
		writeReviewSource(t, cfg.LocalRoot, InboxTargetItem{SourceID: pack + name, Size: 2 << 20, Mtime: stamp.Unix()})
	}
	file := v202OSPath(cfg.LocalRoot, pack+"promo.url")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	write("original")
	if err := os.Chtimes(filepath.Dir(file), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	lc, err := storage.NewLocalClient(cfg.LocalRoot)
	if err != nil {
		t.Fatal(err)
	}
	client := &splitMoveClient{LocalClient: lc, afterFirstMove: func() { write("personal") }}
	database := newTestDB(t)
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return client, nil }),
		WithNowFunc(func() time.Time { return stamp.Add(time.Hour) }),
		WithOpDelayOverride(0, 0),
	)
	rec, err := eng.RunOnce(ctx, nil, "manual")
	if rec == nil || rec.IngestedCount != 2 || rec.DeletedCount != 0 || err == nil {
		t.Fatalf("expected cleanup conflict after both moves: %+v, %v", rec, err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "personal" {
		t.Fatalf("replacement lost: %q, %v", got, err)
	}
}

func TestRollbackPreservesUnrelatedSTRM(t *testing.T) {
	ctx := context.Background()
	env := newV202RollbackEnv(t, config.OrganizeModeCopy, nil)
	env.cfg.Cover.LocalStrmRoot = t.TempDir()
	folder := filepath.Join(env.cfg.Cover.LocalStrmRoot, "三上悠亚", "SSIS-001 日本語タイトル")
	if err := os.MkdirAll(folder, 0755); err != nil {
		t.Fatal(err)
	}
	personal := filepath.Join(folder, "personal.txt")
	if err := os.WriteFile(personal, []byte("mine"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := env.database.SaveConfig(ctx, env.cfg); err != nil {
		t.Fatal(err)
	}
	rb, err := env.eng.RollbackRun(ctx, env.runID)
	if err != nil || !rb.OK {
		t.Fatalf("rollback: %+v %v", rb, err)
	}
	if data, err := os.ReadFile(personal); err != nil || string(data) != "mine" {
		t.Fatalf("personal lost: %q %v", data, err)
	}
}
