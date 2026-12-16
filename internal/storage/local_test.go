package storage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

func newTestLocal(t *testing.T) (*LocalClient, string) {
	t.Helper()
	root := t.TempDir()
	c, err := NewLocalClient(root)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	return c, root
}

func TestNewLocalClientValidation(t *testing.T) {
	if _, err := NewLocalClient(""); err == nil {
		t.Fatal("expected error for empty root")
	}
	if _, err := NewLocalClient(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected error for missing root")
	}
	f := filepath.Join(t.TempDir(), "file.txt")
	_ = os.WriteFile(f, []byte("x"), 0o644)
	if _, err := NewLocalClient(f); err == nil {
		t.Fatal("expected error when root is a file")
	}
	c, _ := newTestLocal(t)
	if c.BackendName() != "local" {
		t.Fatalf("BackendName = %q", c.BackendName())
	}
	if err := c.TestConnection(context.Background()); err != nil {
		t.Fatalf("TestConnection: %v", err)
	}
}

func TestLocalClientBasicOps(t *testing.T) {
	c, root := newTestLocal(t)
	ctx := context.Background()

	libID, err := c.Mkdir(ctx, "/", "lib", nil)
	if err != nil || libID != "/lib" {
		t.Fatalf("Mkdir = (%q, %v)", libID, err)
	}
	// idempotent
	if again, err := c.Mkdir(ctx, "/", "lib", nil); err != nil || again != "/lib" {
		t.Fatalf("Mkdir again = (%q, %v)", again, err)
	}
	nested, err := EnsureDir(ctx, c, "/", "lib/Actor/SSIS-001", nil)
	if err != nil || nested != "/lib/Actor/SSIS-001" {
		t.Fatalf("EnsureDir = (%q, %v)", nested, err)
	}

	id, err := c.UploadFile(ctx, nested, "poster.jpg", []byte("poster-bytes"), nil)
	if err != nil || id != "/lib/Actor/SSIS-001/poster.jpg" {
		t.Fatalf("UploadFile = (%q, %v)", id, err)
	}
	if _, err := c.UploadFile(ctx, nested, "poster.jpg", []byte("other"), nil); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("expected ErrAlreadyExists on duplicate upload, got %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "lib", "Actor", "SSIS-001", "poster.jpg"))
	if err != nil || string(got) != "poster-bytes" {
		t.Fatalf("file content = (%q, %v)", got, err)
	}

	entries, err := c.ListDir(ctx, nested)
	if err != nil || len(entries) != 1 || entries[0].Name != "poster.jpg" || entries[0].IsDir || entries[0].Size != int64(len("poster-bytes")) || entries[0].ID != id {
		t.Fatalf("ListDir = (%+v, %v)", entries, err)
	}
	top, err := c.ListDir(ctx, "/")
	if err != nil || len(top) != 1 || !top[0].IsDir || top[0].Name != "lib" {
		t.Fatalf("ListDir(/) = (%+v, %v)", top, err)
	}

	src, err := c.GetDownloadSource(ctx, id, DownloadOptions{})
	if err != nil || src.LocalPath == "" {
		t.Fatalf("GetDownloadSource = (%+v, %v)", src, err)
	}
	data, err := c.DownloadBytes(ctx, id, 1024, DownloadOptions{})
	if err != nil || string(data) != "poster-bytes" {
		t.Fatalf("DownloadBytes = (%q, %v)", data, err)
	}
	if _, err := c.DownloadBytes(ctx, id, 4, DownloadOptions{}); err == nil {
		t.Fatal("expected size limit error")
	}
	if _, err := c.GetDownloadSource(ctx, nested, DownloadOptions{}); err == nil {
		t.Fatal("directory must not be a download source")
	}

	if err := c.Rename(ctx, id, "folder.jpg", nil); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "lib", "Actor", "SSIS-001", "folder.jpg")); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}
	if err := c.Rename(ctx, "/lib/Actor/SSIS-001/folder.jpg", "../evil.jpg", nil); err == nil {
		t.Fatal("rename with path separator must fail")
	}

	// Move into another dir; destination collision is refused.
	dest, _ := c.Mkdir(ctx, "/", "dest", nil)
	if err := c.Move(ctx, "/lib/Actor/SSIS-001/folder.jpg", dest, nil); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "dest", "folder.jpg")); err != nil {
		t.Fatalf("moved file missing: %v", err)
	}
	_ = os.WriteFile(filepath.Join(root, "lib", "folder.jpg"), []byte("x"), 0o644)
	if err := c.Move(ctx, "/lib/folder.jpg", dest, nil); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("expected ErrAlreadyExists on move collision, got %v", err)
	}

	// Delete + root protection.
	if err := c.Delete(ctx, []string{"/dest/folder.jpg"}, nil, "cleanup"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "dest", "folder.jpg")); !os.IsNotExist(err) {
		t.Fatalf("expected deleted, stat err = %v", err)
	}
	if err := c.Delete(ctx, []string{"/"}, nil, ""); err == nil {
		t.Fatal("deleting root must be refused")
	}
	for _, rootAlias := range []string{"/", ".", "./", "//", root} {
		if err := c.Delete(ctx, []string{rootAlias}, nil, ""); err == nil {
			t.Fatalf("deleting root alias %q must be refused", rootAlias)
		}
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("local root must still exist: %v", err)
	}
	if p, ok := c.ResolveOSPath("/dest"); !ok || p != filepath.Join(root, "dest") {
		t.Fatalf("ResolveOSPath(/dest) = (%q, %v)", p, ok)
	}
	if p, ok := c.ResolveOSPath("../outside"); ok || p != "" {
		t.Fatalf("ResolveOSPath escaping path should fail, got (%q, %v)", p, ok)
	}
	if _, ok := c.ResolveOSPath(""); ok {
		t.Fatal("ResolveOSPath empty string must return false")
	}
	var resolver OSPathResolver = c
	if p, ok := resolver.ResolveOSPath("/"); !ok || p != root {
		t.Fatalf("OSPathResolver.ResolveOSPath(/) = (%q, %v)", p, ok)
	}
	if _, err := c.ListDir(ctx, "/nope"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Fatalf("expected not-found error, got %v", err)
	}
}

func TestLocalClientDryRunDoesNotTouchDisk(t *testing.T) {
	c, root := newTestLocal(t)
	ctx := context.Background()
	pacer := NewPacer(0, 0, 50, true, nil)
	id, err := c.Mkdir(ctx, "/", "ghost", pacer)
	if err != nil || id != "/ghost" {
		t.Fatalf("dry Mkdir = (%q, %v)", id, err)
	}
	if _, err := c.UploadFile(ctx, id, "a.txt", []byte("x"), pacer); err != nil {
		t.Fatalf("dry Upload: %v", err)
	}
	if res, err := c.ReplaceFile(ctx, id, "a.txt", []byte("x"), OverwriteOverwrite, pacer); err != nil || res.Action != ReplaceActionDryRun {
		t.Fatalf("dry ReplaceFile = (%+v, %v)", res, err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("dry-run touched disk: %v", entries)
	}
}

func TestLocalClientRejectsTraversal(t *testing.T) {
	c, root := newTestLocal(t)
	ctx := context.Background()
	outside := t.TempDir()
	_ = os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644)
	_ = os.MkdirAll(filepath.Join(root, "ok"), 0o755)

	bad := []string{"../x", "/../x", "ok/../../x", `..\x`, "/ok/../../" + filepath.Base(outside)}
	for _, ref := range bad {
		if _, err := c.ResolveDir(ctx, ref); !errors.Is(err, ErrPathEscapesRoot) {
			t.Errorf("ResolveDir(%q) err = %v, want ErrPathEscapesRoot", ref, err)
		}
		if _, err := c.ListDir(ctx, ref); err == nil {
			t.Errorf("ListDir(%q) must fail", ref)
		}
		if _, err := c.UploadFile(ctx, ref, "a.txt", []byte("x"), nil); err == nil {
			t.Errorf("UploadFile(%q) must fail", ref)
		}
		if err := c.Delete(ctx, []string{ref}, nil, ""); err == nil {
			t.Errorf("Delete(%q) must fail", ref)
		}
	}
	// Absolute OS path outside the root (and its parent) is rejected, inside is accepted.
	if _, err := c.ResolveDir(ctx, outside); !errors.Is(err, ErrPathEscapesRoot) {
		t.Errorf("absolute path outside root must fail, got err = %v", err)
	}
	if parent := filepath.Dir(root); parent != root && parent != "/" {
		if _, err := c.ResolveDir(ctx, parent); !errors.Is(err, ErrPathEscapesRoot) {
			t.Errorf("parent directory outside root (%q) must fail, got err = %v", parent, err)
		}
	}
	if got, err := c.ResolveDir(ctx, filepath.Join(root, "ok")); err != nil || got != "/ok" {
		t.Errorf("absolute path inside root = (%q, %v), want /ok", got, err)
	}
	if _, err := c.UploadFile(ctx, "/ok", "../escape.txt", []byte("x"), nil); err == nil {
		t.Error("upload with traversal file name must fail")
	}
	if _, err := os.Stat(filepath.Join(root, "escape.txt")); err == nil {
		t.Error("escape.txt should not exist")
	}

	// Symlink inside root pointing outside must not be followed.
	link := filepath.Join(root, "ok", "leak")
	if err := os.Symlink(outside, link); err != nil {
		t.Logf("symlink unavailable (%v); skipping symlink escape checks", err)
		return
	}
	if _, err := c.ListDir(ctx, "/ok/leak"); !errors.Is(err, ErrPathEscapesRoot) {
		t.Errorf("ListDir through escaping symlink = %v, want ErrPathEscapesRoot", err)
	}
	if _, err := c.DownloadBytes(ctx, "/ok/leak/secret.txt", 100, DownloadOptions{}); !errors.Is(err, ErrPathEscapesRoot) {
		t.Errorf("DownloadBytes through escaping symlink = %v, want ErrPathEscapesRoot", err)
	}
	if _, err := c.UploadFile(ctx, "/ok/leak", "x.txt", []byte("x"), nil); !errors.Is(err, ErrPathEscapesRoot) {
		t.Errorf("UploadFile through escaping symlink = %v, want ErrPathEscapesRoot", err)
	}
	// The link itself can be deleted without touching the target.
	if err := c.Delete(ctx, []string{"/ok/leak"}, nil, ""); err != nil {
		t.Errorf("deleting the symlink itself: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "secret.txt")); err != nil {
		t.Errorf("symlink target must survive: %v", err)
	}
}

func TestLocalClientCopyAndLink(t *testing.T) {
	c, root := newTestLocal(t)
	ctx := context.Background()
	_ = os.MkdirAll(filepath.Join(root, "inbox"), 0o755)
	payload := bytes.Repeat([]byte("v"), 4096)
	_ = os.WriteFile(filepath.Join(root, "inbox", "SSIS-001.mp4"), payload, 0o644)

	copied, err := c.CopyFile(ctx, "/inbox/SSIS-001.mp4", "/library/SSIS-001", "SSIS-001-C.mp4", nil)
	if err != nil || copied != "/library/SSIS-001/SSIS-001-C.mp4" {
		t.Fatalf("CopyFile = (%q, %v)", copied, err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "library", "SSIS-001", "SSIS-001-C.mp4")); !bytes.Equal(got, payload) {
		t.Fatal("copied content mismatch")
	}
	if _, err := c.CopyFile(ctx, "/inbox/SSIS-001.mp4", "/library/SSIS-001", "SSIS-001-C.mp4", nil); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("copy over existing = %v, want ErrAlreadyExists", err)
	}
	if _, err := c.CopyFile(ctx, "/inbox", "/library", "", nil); err == nil {
		t.Fatal("copying a directory must fail")
	}
	if _, err := c.CopyFile(ctx, "/inbox/SSIS-001.mp4", "/../out", "", nil); !errors.Is(err, ErrPathEscapesRoot) {
		t.Fatalf("copy to escaping target = %v", err)
	}
	// Same name by default.
	same, err := c.CopyFile(ctx, "/inbox/SSIS-001.mp4", "/library/other", "", nil)
	if err != nil || same != "/library/other/SSIS-001.mp4" {
		t.Fatalf("CopyFile default name = (%q, %v)", same, err)
	}

	hard, err := c.LinkFile(ctx, "/inbox/SSIS-001.mp4", "/library/hard", "", LinkHard, nil)
	if err != nil {
		t.Fatalf("LinkFile hardlink: %v", err)
	}
	srcInfo, _ := os.Stat(filepath.Join(root, "inbox", "SSIS-001.mp4"))
	hardInfo, _ := os.Stat(filepath.Join(root, "library", "hard", "SSIS-001.mp4"))
	if hard != "/library/hard/SSIS-001.mp4" || !os.SameFile(srcInfo, hardInfo) {
		t.Fatalf("hardlink did not share inode: id=%q", hard)
	}
	if _, err := c.LinkFile(ctx, "/inbox/SSIS-001.mp4", "/library/hard", "", LinkHard, nil); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("hardlink over existing = %v", err)
	}

	soft, err := c.LinkFile(ctx, "/inbox/SSIS-001.mp4", "/library/soft", "alias.mp4", LinkSoft, nil)
	if err != nil {
		t.Skipf("symlink creation unavailable here: %v", err)
	}
	if soft != "/library/soft/alias.mp4" {
		t.Fatalf("symlink id = %q", soft)
	}
	if got, err := os.ReadFile(filepath.Join(root, "library", "soft", "alias.mp4")); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("symlink read = (%d bytes, %v)", len(got), err)
	}
	if _, err := c.LinkFile(ctx, "/inbox/SSIS-001.mp4", "/library/x", "", LinkMode("bogus"), nil); err == nil {
		t.Fatal("unknown link mode must fail")
	}
}

func TestIsCrossDeviceErr(t *testing.T) {
	if !isCrossDeviceErr(errors.New("link a b: invalid cross-device link")) {
		t.Fatal("message based detection failed")
	}
	if isCrossDeviceErr(errors.New("permission denied")) || isCrossDeviceErr(nil) {
		t.Fatal("false positive")
	}
	if runtime.GOOS == "windows" {
		if !sameVolume(`C:\a`, `c:\b`) || sameVolume(`C:\a`, `D:\b`) {
			t.Fatal("sameVolume windows semantics")
		}
	}
}

func TestLocalReplaceFilePolicies(t *testing.T) {
	c, root := newTestLocal(t)
	ctx := context.Background()
	dir := filepath.Join(root, "movie")
	_ = os.MkdirAll(dir, 0o755)
	target := filepath.Join(dir, "movie.nfo")

	// Missing -> created for every policy.
	res, err := c.ReplaceFile(ctx, "/movie", "movie.nfo", []byte("v1"), OverwriteFailIfExists, nil)
	if err != nil || res.Action != ReplaceActionCreated || res.ID != "/movie/movie.nfo" {
		t.Fatalf("create = (%+v, %v)", res, err)
	}
	// fail_if_exists keeps the original.
	if _, err := c.ReplaceFile(ctx, "/movie", "movie.nfo", []byte("v2"), OverwriteFailIfExists, nil); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("fail_if_exists = %v", err)
	}
	// Unknown policy strings are treated conservatively as fail_if_exists.
	if _, err := c.ReplaceFile(ctx, "/movie", "movie.nfo", []byte("v2"), OverwritePolicy("???"), nil); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("unknown policy = %v", err)
	}
	// fill_missing leaves it and returns the existing ID.
	res, err = c.ReplaceFile(ctx, "/movie", "movie.nfo", []byte("v2"), OverwriteFillMissing, nil)
	if err != nil || res.Action != ReplaceActionSkipped || res.ID != "/movie/movie.nfo" {
		t.Fatalf("fill_missing = (%+v, %v)", res, err)
	}
	if b, _ := os.ReadFile(target); string(b) != "v1" {
		t.Fatalf("fill_missing modified file: %q", b)
	}
	// overwrite replaces and leaves no backup/temp files behind.
	res, err = c.ReplaceFile(ctx, "/movie", "movie.nfo", []byte("v3"), OverwriteOverwrite, nil)
	if err != nil || res.Action != ReplaceActionReplaced || len(res.Warnings) != 0 {
		t.Fatalf("overwrite = (%+v, %v)", res, err)
	}
	if b, _ := os.ReadFile(target); string(b) != "v3" {
		t.Fatalf("overwrite content = %q", b)
	}
	des, _ := os.ReadDir(dir)
	if len(des) != 1 {
		names := []string{}
		for _, d := range des {
			names = append(names, d.Name())
		}
		t.Fatalf("leftover files after overwrite: %v", names)
	}
	// A directory with the same name is never replaced.
	_ = os.MkdirAll(filepath.Join(dir, "extrafanart"), 0o755)
	if _, err := c.ReplaceFile(ctx, "/movie", "extrafanart", []byte("x"), OverwriteOverwrite, nil); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("replace over dir = %v", err)
	}
	if _, err := c.ReplaceFile(ctx, "/movie", "../x.nfo", []byte("x"), OverwriteOverwrite, nil); err == nil {
		t.Fatal("traversal file name must fail")
	}
}

func TestNewClientFromConfigLocal(t *testing.T) {
	root := t.TempDir()
	cli, err := NewClientFromConfig(config.AppConfig{Backend: config.BackendLocal, LocalRoot: root})
	if err != nil {
		t.Fatalf("NewClientFromConfig(local): %v", err)
	}
	lc, ok := cli.(*LocalClient)
	if !ok || lc.BackendName() != "local" {
		t.Fatalf("unexpected client %T", cli)
	}
	if _, ok := cli.(FileReplaceClient); !ok {
		t.Fatal("LocalClient must implement FileReplaceClient")
	}
	if _, ok := cli.(FileCopyClient); !ok {
		t.Fatal("LocalClient must implement FileCopyClient")
	}
	if _, ok := cli.(FileLinkClient); !ok {
		t.Fatal("LocalClient must implement FileLinkClient")
	}
	// Factory path used by the engine also resolves the local backend.
	if c2, err := NewClientFactory()(config.AppConfig{Backend: config.BackendLocal, LocalRoot: root}); err != nil || c2.BackendName() != "local" {
		t.Fatalf("factory local = (%v, %v)", c2, err)
	}
	if _, err := NewClientFromConfig(config.AppConfig{Backend: config.BackendLocal}); err == nil {
		t.Fatal("local backend without root must fail")
	}
}

func TestCollectResourceOnLocalClient(t *testing.T) {
	c, root := newTestLocal(t)
	_ = os.MkdirAll(filepath.Join(root, "a", "b"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "a", "x.mp4"), []byte("1"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "a", "b", "y.srt"), []byte("2"), 0o644)
	files, err := CollectResource(context.Background(), c, Entry{ID: "/a", Name: "a", IsDir: true}, 3)
	if err != nil || len(files) != 2 {
		t.Fatalf("CollectResource = (%v, %v)", files, err)
	}
	skipped, err := CollectResourceExcluding(context.Background(), c, Entry{ID: "/a", Name: "a", IsDir: true}, 3, map[string]struct{}{"/a/b/": {}})
	if err != nil || len(skipped) != 1 || skipped[0].Name != "x.mp4" {
		t.Fatalf("CollectResourceExcluding = (%v, %v)", skipped, err)
	}
}

func TestLocalSafeDeleteAndInstanceID(t *testing.T) {
	c, root := newTestLocal(t)
	ctx := context.Background()
	_ = os.MkdirAll(filepath.Join(root, "d", "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "d", "a.txt"), []byte("abc"), 0o644)

	if err := c.DeleteFile(ctx, "/d/sub", nil, ""); !errors.Is(err, ErrIsDirectory) {
		t.Fatalf("DeleteFile(dir) = %v, want ErrIsDirectory", err)
	}
	if err := c.DeleteEmptyDir(ctx, "/d/a.txt", nil, ""); !errors.Is(err, ErrNotDirectory) {
		t.Fatalf("DeleteEmptyDir(file) = %v, want ErrNotDirectory", err)
	}
	// Non-empty dir is preserved (concurrent write survives).
	if err := c.DeleteEmptyDir(ctx, "/d", nil, ""); err == nil {
		t.Fatal("DeleteEmptyDir on non-empty dir must fail")
	}
	if _, err := os.Stat(filepath.Join(root, "d", "a.txt")); err != nil {
		t.Fatalf("file inside non-empty dir must survive: %v", err)
	}
	if err := c.DeleteEmptyDir(ctx, "/", nil, ""); err == nil {
		t.Fatal("root must never be deleted")
	}
	if err := c.DeleteFile(ctx, "/d/a.txt", nil, ""); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if err := c.DeleteEmptyDir(ctx, "/d/sub", nil, ""); err != nil {
		t.Fatalf("DeleteEmptyDir(sub): %v", err)
	}
	if err := c.DeleteEmptyDir(ctx, "/d", nil, ""); err != nil {
		t.Fatalf("DeleteEmptyDir(d): %v", err)
	}
	id := c.StorageInstanceID()
	if !strings.HasPrefix(id, "local:") {
		t.Fatalf("StorageInstanceID = %q", id)
	}
	c2, _ := newTestLocal(t)
	if c2.StorageInstanceID() == id {
		t.Fatal("different roots must have different instance IDs")
	}
}

func TestComputeFileSHA256DetectsMiddleByteChange(t *testing.T) {
	c, root := newTestLocal(t)
	ctx := context.Background()
	p := filepath.Join(root, "v.mp4")
	data := bytes.Repeat([]byte("x"), 1<<20)
	_ = os.WriteFile(p, data, 0o644)
	st, _ := os.Stat(p)
	h1, err := ComputeFileSHA256(ctx, c, "/v.mp4")
	if err != nil || !IsContentHash(h1) {
		t.Fatalf("ComputeFileSHA256 = (%q, %v)", h1, err)
	}
	data[len(data)/2] = 'y'
	_ = os.WriteFile(p, data, 0o644)
	_ = os.Chtimes(p, st.ModTime(), st.ModTime())
	h2, err := ComputeFileSHA256(ctx, c, "/v.mp4")
	if err != nil || h1 == h2 {
		t.Fatalf("middle-byte mutation must change hash: %q vs %q (%v)", h1, h2, err)
	}
	if IsContentHash("jav:ssis-001") {
		t.Fatal("dedup keys are not content hashes")
	}
}
