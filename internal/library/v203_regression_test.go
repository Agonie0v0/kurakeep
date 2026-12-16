package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func putTestFile(t *testing.T, root, rel, data string) string {
	t.Helper()
	file := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
	return file
}

func scanOne(t *testing.T, s *Service, rootPath string) (*db.LibraryRoot, db.MediaItem) {
	t.Helper()
	ctx := context.Background()
	r, err := s.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: rootPath})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.ScanRoot(ctx, r.ID); err != nil || len(res.Errors) > 0 {
		t.Fatalf("scan: %+v %v", res, err)
	}
	items, n, err := s.ListItems(ctx, db.MediaFilter{RootID: r.ID})
	if err != nil || n != 1 {
		t.Fatalf("items: %d %v", n, err)
	}
	return r, items[0].MediaItem
}

func TestV203RecheckVideoRenameBeforePublishing(t *testing.T) {
	first := db.MediaFile{FileName: "old.mp4", Kind: "video", Fingerprint: "sha256:" + strings.Repeat("a", 64)}
	second := db.MediaFile{FileName: "new.mp4", Kind: "video", Fingerprint: "sha256:" + strings.Repeat("b", 64)}
	for _, moved := range []bool{false, true} {
		candidate := second
		if err := checkIndexedVideos([]db.MediaFile{first}, []db.MediaFile{candidate}, moved); !errors.Is(err, ErrIdentityConflict) {
			t.Fatalf("different contents accepted after rename: %v", err)
		}
		candidate.Fingerprint = first.Fingerprint
		if err := checkIndexedVideos([]db.MediaFile{first}, []db.MediaFile{candidate}, moved); err != nil {
			t.Fatal(err)
		}
	}
}

func TestV203StorageChangeBlocksRootDeleteAndReorganize(t *testing.T) {
	ctx := context.Background()
	d, cov, dataDir, rootA := setupTestEnv(t)
	rootB := t.TempDir()
	const rel = "Movies/Old/SSIS-001.mp4"
	a := putTestFile(t, rootA, rel, "original")
	b := putTestFile(t, rootB, rel, "original")
	st, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(b, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	s := New(d, cov, nil, Options{DataDir: dataDir})
	r, item := scanOne(t, s, "/Movies")
	cfg, _ := d.LoadConfig(ctx)
	cfg.LocalRoot = rootB
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScanRoot(ctx, r.ID); err == nil {
		t.Fatal("wrong instance scan accepted")
	}
	if _, err := s.ReorganizeItem(ctx, item.ID, ReorganizeOptions{DirTemplate: "{number}"}); err == nil {
		t.Fatal("wrong instance reorganized")
	}
	if err := s.RemoveRoot(ctx, r.ID, true, true); err == nil {
		t.Fatal("wrong instance deletion accepted")
	}
	for _, p := range []string{a, b} {
		if got, err := os.ReadFile(p); err != nil || string(got) != "original" {
			t.Fatalf("%s modified: %q %v", p, got, err)
		}
	}
	cfg.LocalRoot = rootA
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	putTestFile(t, rootA, rel, "replaced")
	if err := os.Chtimes(a, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReorganizeItem(ctx, item.ID, ReorganizeOptions{}); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("source swap allowed: %v", err)
	}
}

func TestV203LegacyUpgradeRequiresExplicitClaim(t *testing.T) {
	ctx := context.Background()
	d, cov, dataDir, root := setupTestEnv(t)
	const rel = "Movies/Old/SSIS-001.mp4"
	putTestFile(t, root, rel, "original")
	svc := New(d, cov, nil, Options{DataDir: dataDir})
	r, item := scanOne(t, svc, "/Movies")
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dataDir, "kurakeep.db"))
	if err != nil {
		t.Fatal(err)
	}
	// Recreate the legacy columns and reopen using the production schema upgrader.
	for _, stmt := range []string{
		"DROP TRIGGER media_items_scan_revision",
		"DROP INDEX idx_media_items_storage_scope",
		"ALTER TABLE library_roots DROP COLUMN storage_scope",
		"ALTER TABLE media_items DROP COLUMN scan_revision",
		"ALTER TABLE media_items DROP COLUMN storage_scope",
		"UPDATE media_items SET item_key='work:/movies/old::jav:ssis-001'",
		"UPDATE media_files SET mtime=0, fingerprint=''",
	} {
		if _, err := old.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	file := putTestFile(t, root, rel, "replaced")
	d, err = db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	svc = New(d, cov, nil, Options{DataDir: dataDir})
	scan, err := svc.ScanRoot(ctx, r.ID)
	if err != nil || scan.ClaimRequired == nil || scan.UpdatedItems != 0 {
		t.Fatalf("weak identity auto-bound: %+v %v", scan, err)
	}
	if err := svc.RemoveRoot(ctx, r.ID, true, true); err == nil {
		t.Fatal("old delete accepted")
	}
	if _, err := svc.ReorganizeItem(ctx, item.ID, ReorganizeOptions{}); err == nil {
		t.Fatal("old reorganize accepted")
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "replaced" {
		t.Fatalf("replaced file lost: %q %v", got, err)
	}
	wrong := *scan.ClaimRequired
	wrong.ConfirmStorageScope += "-other"
	if _, err := svc.ScanRootWithOptions(ctx, r.ID, wrong); err == nil {
		t.Fatal("stale confirmation accepted")
	}
	putTestFile(t, root, rel, "different-size")
	if result, err := svc.ScanRootWithOptions(ctx, r.ID, *scan.ClaimRequired); err != nil || len(result.Errors) == 0 || result.UpdatedItems != 0 {
		t.Fatalf("size mismatch adopted: %+v %v", result, err)
	}
	putTestFile(t, root, rel, "original")
	if result, err := svc.ScanRootWithOptions(ctx, r.ID, *scan.ClaimRequired); err != nil || result.UpdatedItems != 1 || len(result.Errors) != 0 {
		t.Fatalf("claim original: %+v %v", result, err)
	}
	files, err := d.ListMediaFiles(ctx, item.ID)
	if err != nil || len(files) != 1 || !storage.IsContentHash(files[0].Fingerprint) || files[0].Mtime <= 0 {
		t.Fatalf("missing baseline: %+v %v", files, err)
	}
}

type libraryHookClient struct {
	*storage.LocalClient
	afterList   func(string)
	afterDelete func(string)
	beforeMove  func(string) error
}

func (c *libraryHookClient) ListDir(ctx context.Context, id string) ([]storage.Entry, error) {
	entries, err := c.LocalClient.ListDir(ctx, id)
	if err == nil && c.afterList != nil {
		c.afterList(id)
	}
	return entries, err
}
func (c *libraryHookClient) DeleteFile(ctx context.Context, id string, p *storage.Pacer, what string) error {
	if err := c.LocalClient.DeleteFile(ctx, id, p, what); err != nil {
		return err
	}
	if c.afterDelete != nil {
		c.afterDelete(id)
	}
	return nil
}
func (c *libraryHookClient) Move(ctx context.Context, id, dest string, p *storage.Pacer) error {
	if c.beforeMove != nil {
		if err := c.beforeMove(id); err != nil {
			return err
		}
	}
	return c.LocalClient.Move(ctx, id, dest, p)
}
func hookedLibrary(t *testing.T) (*Service, *libraryHookClient, string) {
	t.Helper()
	d, cov, dir, root := setupTestEnv(t)
	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	c := &libraryHookClient{LocalClient: lc}
	s := New(d, cov, func(config.AppConfig) (storage.Client, error) { return c, nil }, Options{DataDir: dir})
	return s, c, root
}

func TestV203DeleteChecksNextFileAfterFirstDelete(t *testing.T) {
	s, c, root := hookedLibrary(t)
	putTestFile(t, root, "Movies/SSIS-001-CD1.mp4", "first")
	putTestFile(t, root, "Movies/SSIS-001-CD2.mp4", "second")
	r, _ := scanOne(t, s, "/Movies")
	swapped := ""
	c.afterDelete = func(id string) {
		c.afterDelete = nil
		other := "Movies/SSIS-001-CD2.mp4"
		if strings.Contains(id, "CD2") {
			other = "Movies/SSIS-001-CD1.mp4"
		}
		swapped = putTestFile(t, root, other, "different replacement file")
	}
	if err := removeRootConfirmed(t, context.Background(), s, r.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(swapped); err != nil || string(got) != "different replacement file" {
		t.Fatalf("concurrent write lost: %q %v", got, err)
	}
}

func TestV203ReorganizePartsRollbackAndSyncAssets(t *testing.T) {
	ctx := context.Background()
	s, c, root := hookedLibrary(t)
	const first = "SSIS-001-CD1.mp4"
	const second = "SSIS-001-CD2.mp4"
	const src = "Movies/Old/"
	const dst = "Movies/SSIS-001/"
	for _, name := range []string{first, second, "poster.jpg", "movie.nfo", "SSIS-001-CD1.zh.srt", "extrafanart/1.jpg"} {
		putTestFile(t, root, src+name, name)
	}
	r, item := scanOne(t, s, "/Movies")
	opts := ReorganizeOptions{Mode: config.OrganizeModeMove, DirTemplate: "{number}", FileTemplate: "{number}{part}"}
	collision := putTestFile(t, root, dst+second, "exists")
	var calls int
	c.beforeMove = func(id string) error { calls++; return nil }
	for _, preview := range []bool{true, false} {
		opts.DryRun = preview
		if _, err := s.ReorganizeItem(ctx, item.ID, opts); !errors.Is(err, storage.ErrAlreadyExists) || calls != 0 {
			t.Fatalf("preview=%v moved=%d err=%v", preview, calls, err)
		}
	}
	if err := os.Remove(collision); err != nil {
		t.Fatal(err)
	}
	opts.FileTemplate = "{number}"
	if _, err := s.ReorganizeItem(ctx, item.ID, opts); !errors.Is(err, storage.ErrAlreadyExists) || calls != 0 {
		t.Fatalf("duplicate output moved=%d err=%v", calls, err)
	}
	opts.FileTemplate = "{number}{part}"
	c.beforeMove = func(id string) error {
		calls++
		if calls == 2 {
			return errors.New("second file failed")
		}
		return nil
	}
	if _, err := s.ReorganizeItem(ctx, item.ID, opts); err == nil || calls != 3 {
		t.Fatalf("rollback: calls=%d err=%v", calls, err)
	}
	for _, name := range []string{first, second} {
		if got, err := os.ReadFile(filepath.Join(root, src, name)); err != nil || string(got) != name {
			t.Fatalf("lost part: %q %v", got, err)
		}
	}
	if original, err := s.getItem(ctx, item.ID); err != nil || original.TargetDir != item.TargetDir || original.ScanRevision != item.ScanRevision {
		t.Fatalf("index changed: %+v %v", original, err)
	}
	c.beforeMove = nil
	if _, err := s.ReorganizeItem(ctx, item.ID, opts); err != nil {
		t.Fatal(err)
	}
	assets, err := s.db.ListMediaAssets(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	present := 0
	for _, asset := range assets {
		if asset.Status != "present" {
			continue
		}
		present++
		if !strings.HasPrefix(asset.LocalPath, "/"+dst) || asset.LocalPath != asset.CloudFileID {
			t.Fatalf("stale asset: %+v", asset)
		}
		if _, err := os.Stat(filepath.Join(root, asset.LocalPath)); err != nil {
			t.Fatal(err)
		}
	}
	if present != 4 {
		t.Fatalf("expected 4 tracked assets: %+v", assets)
	}
	if err := os.Remove(filepath.Join(root, dst, "poster.jpg")); err != nil {
		t.Fatal(err)
	}
	if res, err := s.ScanRoot(ctx, r.ID); err != nil || len(res.Errors) > 0 {
		t.Fatalf("rescan: %+v %v", res, err)
	}
	assets, _ = s.db.ListMediaAssets(ctx, item.ID)
	for _, a := range assets {
		if a.Kind == "poster" && a.Status != "missing" {
			t.Fatalf("stale poster: %+v", a)
		}
	}
}

func TestV203ConcurrentIngestRootChangeAndUpdateConflict(t *testing.T) {
	ctx := context.Background()
	s, c, root := hookedLibrary(t)
	putTestFile(t, root, "Movies/Old/SSIS-001.mp4", "original")
	r, item := scanOne(t, s, "/Movies")
	c.afterList = func(dir string) {
		if dir != "/Movies" {
			return
		}
		c.afterList = nil
		putTestFile(t, root, "Movies/Added/ABP-200.mp4", "new")
		err := s.db.InsertHistory(ctx, &db.HistoryItem{RunID: 1, Ts: 1700000000, MediaType: "jav", Action: "ingested", OriginalName: "ABP-200.mp4", JavNumber: "ABP-200", KeptFiles: []string{"ABP-200.mp4"}, TargetDir: "/Movies/Added", StorageScope: item.StorageScope})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scan, err := s.ScanRoot(ctx, r.ID); err != nil || scan.TotalItems != 2 {
		t.Fatalf("concurrent ingest lost: %+v %v", scan, err)
	}
	if _, err := s.AddRoot(ctx, RootInput{RootPath: "/Duplicate", Backend: "local"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateRoot(ctx, r.ID, RootInput{RootPath: "/Duplicate"}); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, n, err := s.ListItems(ctx, db.MediaFilter{RootID: r.ID}); err != nil || n != 2 {
		t.Fatalf("detached after conflict: %d %v", n, err)
	}
	c.afterList = func(dir string) {
		if dir != "/Movies" {
			return
		}
		c.afterList = nil
		if _, err := s.UpdateRoot(ctx, r.ID, RootInput{RootPath: "/New"}); err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.ScanRootWithOptions(ctx, r.ID, ScanOptions{ConfirmRootPath: "/Movies", ConfirmStorageScope: item.StorageScope})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("stale scan not cancelled: %v", err)
	}
	if _, n, err := s.ListItems(ctx, db.MediaFilter{RootID: r.ID}); err != nil || n != 0 {
		t.Fatalf("stale items came back: %d %v", n, err)
	}
}

func TestV203ReorganizeOnlyVerifiedLocalArtifacts(t *testing.T) {
	ctx := context.Background()
	d, cov, dataDir, root := setupTestEnv(t)
	strm := t.TempDir()
	cfg, _ := d.LoadConfig(ctx)
	cfg.Cover.LocalStrmRoot = strm
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	putTestFile(t, root, "Movies/Old/SSIS-001.mp4", "video")
	putTestFile(t, strm, "Old/owned.nfo", "generated")
	private := putTestFile(t, strm, "Old/private.nfo", "private")
	svc := New(d, cov, nil, Options{DataDir: dataDir})
	_, item := scanOne(t, svc, "/Movies")
	h := db.HistoryItem{RunID: 99, StorageScope: item.StorageScope, MediaType: "jav", Action: "ingested", JavNumber: item.Number, OriginalName: "SSIS-001.mp4", TargetDir: item.TargetDir, TargetDirID: item.TargetDirID, KeptFiles: []string{"SSIS-001.mp4"}, PrimaryFileID: item.PrimaryFileID, FileSize: item.FileSize}
	if err := d.InsertHistory(ctx, &h); err != nil {
		t.Fatal(err)
	}
	lc, err := storage.NewLocalClient(strm)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := storage.ComputeFileSHA256(ctx, lc, "/Old/owned.nfo")
	if err != nil {
		t.Fatal(err)
	}
	meta, err := json.Marshal(map[string]any{"storage_instance_id": item.StorageScope, "artifact_scope": lc.StorageInstanceID(), "recorded_creation": true, "identity_captured": true, "size": 9, "fingerprint": fp})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.InsertRunAction(ctx, &db.RunAction{RunID: 99, HistoryID: h.ID, ActionType: "artifact", DstID: "/Old/owned.nfo", Status: "applied", MetaJSON: string(meta)}); err != nil {
		t.Fatal(err)
	}
	result, err := svc.ReorganizeItem(ctx, item.ID, ReorganizeOptions{Mode: config.OrganizeModeMove, DirTemplate: "{number}", FileTemplate: "{number}"})
	if err != nil || len(result.Warnings) == 0 {
		t.Fatalf("unexpected result: %+v %v", result, err)
	}
	if data, err := os.ReadFile(private); err != nil || string(data) != "private" {
		t.Fatalf("private file moved: %q %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(strm, "SSIS-001", "owned.nfo")); err != nil || string(data) != "generated" {
		t.Fatalf("missing generated artifact: %q %v / %+v", data, err, result)
	}
	if actions, err := d.ListRunActions(ctx, 99); err != nil || len(actions) != 1 || actions[0].DstID != "/SSIS-001/owned.nfo" {
		t.Fatalf("receipt not updated: %+v %v", actions, err)
	}
}
