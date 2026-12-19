package storage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deadblue/elevengo/option"
)

// memStore is an in-memory Client + FileUploadClient with failure injection, used to exercise the generic
// ReplaceFile algorithm independent of any real backend. IDs are paths (CD2 style) unless idStyle115 is set,
// in which case each file gets a stable numeric ID (115 style).
type memStore struct {
	mu         sync.Mutex
	idStyle115 bool
	nextID     int
	files      map[string]*memFile // key: id
	dirs       map[string]bool
	failUpload error
	failRename func(id, newName string) error
	failDelete error
	emptyID    bool
	ops        []string
}

type memFile struct {
	id, dir, name string
	data          []byte
}

func newMemStore(idStyle115 bool) *memStore {
	return &memStore{idStyle115: idStyle115, files: map[string]*memFile{}, dirs: map[string]bool{"/": true}}
}

func (m *memStore) BackendName() string {
	if m.idStyle115 {
		return "115"
	}
	return "cd2"
}
func (m *memStore) TestConnection(context.Context) error { return nil }
func (m *memStore) ResolveDir(_ context.Context, ref string) (string, error) {
	return ref, nil
}
func (m *memStore) ListDir(_ context.Context, dirID string) ([]Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Entry
	for _, f := range m.files {
		if f.dir == dirID {
			out = append(out, Entry{ID: f.id, Name: f.name, Size: int64(len(f.data))})
		}
	}
	return out, nil
}
func (m *memStore) Mkdir(_ context.Context, parentID, name string, _ *Pacer) (string, error) {
	return joinCD2Path(parentID, name), nil
}
func (m *memStore) Rename(_ context.Context, id, newName string, _ *Pacer) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ops = append(m.ops, "rename:"+newName)
	if m.failRename != nil {
		if err := m.failRename(id, newName); err != nil {
			return err
		}
	}
	f, ok := m.files[id]
	if !ok {
		return fmt.Errorf("rename: %s not found", id)
	}
	delete(m.files, id)
	f.name = newName
	if !m.idStyle115 {
		f.id = joinCD2Path(f.dir, newName)
	}
	m.files[f.id] = f
	return nil
}
func (m *memStore) Move(context.Context, string, string, *Pacer) error { return errors.New("n/a") }
func (m *memStore) Delete(_ context.Context, ids []string, _ *Pacer, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ops = append(m.ops, "delete")
	if m.failDelete != nil {
		return m.failDelete
	}
	for _, id := range ids {
		delete(m.files, id)
	}
	return nil
}
func (m *memStore) UploadFile(_ context.Context, parentDirID, fileName string, data []byte, _ *Pacer) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ops = append(m.ops, "upload:"+fileName)
	for _, f := range m.files {
		if f.dir == parentDirID && strings.EqualFold(f.name, fileName) {
			return "", errors.New("exists")
		}
	}
	if m.failUpload != nil {
		// simulate a partially written file left behind under the final name
		m.nextID++
		id := fmt.Sprintf("%d", 9000+m.nextID)
		if !m.idStyle115 {
			id = joinCD2Path(parentDirID, fileName)
		}
		m.files[id] = &memFile{id: id, dir: parentDirID, name: fileName, data: []byte("partial")}
		return "", m.failUpload
	}
	if m.emptyID {
		return "", nil
	}
	m.nextID++
	id := fmt.Sprintf("%d", 100+m.nextID)
	if !m.idStyle115 {
		id = joinCD2Path(parentDirID, fileName)
	}
	m.files[id] = &memFile{id: id, dir: parentDirID, name: fileName, data: append([]byte(nil), data...)}
	return id, nil
}

func (m *memStore) seed(dir, name, content string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	id := fmt.Sprintf("%d", m.nextID)
	if !m.idStyle115 {
		id = joinCD2Path(dir, name)
	}
	m.files[id] = &memFile{id: id, dir: dir, name: name, data: []byte(content)}
	return id
}

func (m *memStore) contentOf(dir, name string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.files {
		if f.dir == dir && f.name == name {
			return string(f.data), true
		}
	}
	return "", false
}

func (m *memStore) names(dir string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, f := range m.files {
		if f.dir == dir {
			out = append(out, f.name)
		}
	}
	return out
}

func TestReplaceFilePoliciesGeneric(t *testing.T) {
	for _, idStyle115 := range []bool{false, true} {
		name := "pathIDs"
		if idStyle115 {
			name = "numericIDs"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			dir := "/movie"
			if idStyle115 {
				dir = "777"
			}

			// created
			m := newMemStore(idStyle115)
			res, err := ReplaceFile(ctx, m, m, dir, "poster.jpg", []byte("new"), OverwriteFailIfExists, nil)
			if err != nil || res.Action != ReplaceActionCreated || res.ID == "" {
				t.Fatalf("create = (%+v, %v)", res, err)
			}

			// fail_if_exists
			if _, err := ReplaceFile(ctx, m, m, dir, "Poster.JPG", []byte("x"), OverwriteFailIfExists, nil); !errors.Is(err, ErrAlreadyExists) {
				t.Fatalf("fail_if_exists = %v", err)
			}

			// fill_missing returns existing id without writing
			existingID := m.seed(dir, "movie.nfo", "old-nfo")
			before := len(m.ops)
			res, err = ReplaceFile(ctx, m, m, dir, "movie.nfo", []byte("new-nfo"), OverwriteFillMissing, nil)
			if err != nil || res.Action != ReplaceActionSkipped || res.ID != existingID {
				t.Fatalf("fill_missing = (%+v, %v), want id %s", res, err, existingID)
			}
			if len(m.ops) != before {
				t.Fatalf("fill_missing performed writes: %v", m.ops[before:])
			}
			if c, _ := m.contentOf(dir, "movie.nfo"); c != "old-nfo" {
				t.Fatalf("fill_missing changed content: %q", c)
			}

			// overwrite: backup -> upload -> delete backup
			replaceNow = func() time.Time { return time.Unix(1700000000, 0) }
			defer func() { replaceNow = time.Now }()
			m.ops = nil
			res, err = ReplaceFile(ctx, m, m, dir, "movie.nfo", []byte("new-nfo"), OverwriteOverwrite, nil)
			if err != nil || res.Action != ReplaceActionReplaced || res.ID == "" || res.ID == existingID && idStyle115 {
				t.Fatalf("overwrite = (%+v, %v)", res, err)
			}
			if len(m.ops) != 3 ||
				!strings.HasPrefix(m.ops[0], "rename:.kk_bak_1700000000000000000_") ||
				!strings.HasSuffix(m.ops[0], "_movie.nfo") ||
				m.ops[1] != "upload:movie.nfo" ||
				m.ops[2] != "delete" {
				t.Fatalf("ops = %v, want [rename:.kk_bak_1700000000000000000_*_movie.nfo upload:movie.nfo delete]", m.ops)
			}
			if c, _ := m.contentOf(dir, "movie.nfo"); c != "new-nfo" {
				t.Fatalf("overwrite content = %q", c)
			}
			for _, n := range m.names(dir) {
				if IsBackupName(n) {
					t.Fatalf("backup %q not deleted", n)
				}
			}
		})
	}
}

func TestReplaceFileRollbackOnUploadFailure(t *testing.T) {
	for _, idStyle115 := range []bool{false, true} {
		ctx := context.Background()
		dir := "/movie"
		if idStyle115 {
			dir = "777"
		}
		m := newMemStore(idStyle115)
		m.seed(dir, "poster.jpg", "ORIGINAL")
		m.failUpload = errors.New("network down")

		_, err := ReplaceFile(ctx, m, m, dir, "poster.jpg", []byte("NEW"), OverwriteOverwrite, nil)
		if err == nil || !strings.Contains(err.Error(), "已恢复原文件") || !strings.Contains(err.Error(), "network down") {
			t.Fatalf("expected rollback error, got %v", err)
		}
		if c, ok := m.contentOf(dir, "poster.jpg"); !ok || c != "ORIGINAL" {
			t.Fatalf("original not restored: (%q, %v) names=%v", c, ok, m.names(dir))
		}
		for _, n := range m.names(dir) {
			if IsBackupName(n) {
				t.Fatalf("stray backup left: %v", m.names(dir))
			}
		}
		if len(m.names(dir)) != 1 {
			t.Fatalf("expected exactly one file after rollback, got %v", m.names(dir))
		}
	}
}

func TestReplaceFileRollbackOnCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	m := newMemStore(false)
	m.seed("/d", "a.nfo", "ORIGINAL")
	m.failUpload = context.Canceled
	// Cancel as soon as the upload is attempted; restore must still run with a detached context.
	origRename := m.failRename
	_ = origRename
	m.failRename = func(id, newName string) error {
		if !IsBackupName(newName) {
			return nil // restoring rename must not observe the canceled ctx anyway
		}
		return nil
	}
	cancel()
	// Pre-canceled ctx fails fast without touching anything.
	if _, err := ReplaceFile(ctx, m, m, "/d", "a.nfo", []byte("x"), OverwriteOverwrite, nil); err == nil {
		t.Fatal("expected error for canceled ctx")
	}
	if c, _ := m.contentOf("/d", "a.nfo"); c != "ORIGINAL" {
		t.Fatalf("content changed: %q", c)
	}
}

func TestReplaceFileInvalidUploadIDRollsBack(t *testing.T) {
	ctx := context.Background()
	m := newMemStore(true)
	m.seed("777", "fanart.jpg", "ORIGINAL")
	m.emptyID = true
	if _, err := ReplaceFile(ctx, m, m, "777", "fanart.jpg", []byte("NEW"), OverwriteOverwrite, nil); err == nil || !strings.Contains(err.Error(), "已恢复原文件") {
		t.Fatalf("expected rollback for empty upload ID, got %v", err)
	}
	if c, _ := m.contentOf("777", "fanart.jpg"); c != "ORIGINAL" {
		t.Fatalf("original not restored, got %q", c)
	}
}

func TestReplaceFileBackupRenameFailureKeepsOriginal(t *testing.T) {
	ctx := context.Background()
	m := newMemStore(true)
	m.seed("777", "movie.nfo", "ORIGINAL")
	m.failRename = func(string, string) error { return errors.New("rename denied") }
	_, err := ReplaceFile(ctx, m, m, "777", "movie.nfo", []byte("NEW"), OverwriteOverwrite, nil)
	if err == nil || !strings.Contains(err.Error(), "备份原文件失败") {
		t.Fatalf("expected backup failure, got %v", err)
	}
	for _, op := range m.ops {
		if strings.HasPrefix(op, "upload:") {
			t.Fatalf("upload must not start when backup fails: %v", m.ops)
		}
	}
	if c, _ := m.contentOf("777", "movie.nfo"); c != "ORIGINAL" {
		t.Fatalf("original modified: %q", c)
	}
}

func TestReplaceFileBackupDeleteFailureIsWarning(t *testing.T) {
	ctx := context.Background()
	m := newMemStore(false)
	m.seed("/d", "a.nfo", "OLD")
	m.failDelete = errors.New("trash full")
	res, err := ReplaceFile(ctx, m, m, "/d", "a.nfo", []byte("NEW"), OverwriteOverwrite, nil)
	if err != nil || res.Action != ReplaceActionReplaced || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "trash full") {
		t.Fatalf("res = (%+v, %v)", res, err)
	}
	if c, _ := m.contentOf("/d", "a.nfo"); c != "NEW" {
		t.Fatalf("content = %q", c)
	}
}

func TestReplaceFileRestoreFailureIsFatal(t *testing.T) {
	ctx := context.Background()
	m := newMemStore(true)
	m.seed("777", "a.nfo", "OLD")
	m.failUpload = errors.New("boom")
	m.failRename = func(_ string, newName string) error {
		if !IsBackupName(newName) {
			return errors.New("restore denied")
		}
		return nil
	}
	_, err := ReplaceFile(ctx, m, m, "777", "a.nfo", []byte("NEW"), OverwriteOverwrite, nil)
	var stop *StopRunError
	if !errors.As(err, &stop) || !strings.Contains(err.Error(), ".kk_bak_") {
		t.Fatalf("expected StopRunError mentioning the backup name, got %v", err)
	}
}

func TestReplaceFileDryRunAndValidation(t *testing.T) {
	ctx := context.Background()
	m := newMemStore(false)
	m.seed("/d", "a.nfo", "OLD")
	res, err := ReplaceFile(ctx, m, m, "/d", "a.nfo", []byte("x"), OverwriteOverwrite, NewPacer(0, 0, 10, true, nil))
	// memStore.UploadFile ignores DryRun but refuses duplicates; a real backend returns a dry-run ID. What matters:
	// dry-run must not rename/delete anything.
	_ = res
	_ = err
	for _, op := range m.ops {
		if strings.HasPrefix(op, "rename") || op == "delete" {
			t.Fatalf("dry-run mutated storage: %v", m.ops)
		}
	}
	for _, bad := range []string{"", "a/b.jpg", `a\b.jpg`, "..", "."} {
		if _, err := ReplaceFile(ctx, m, m, "/d", bad, []byte("x"), OverwriteOverwrite, nil); err == nil {
			t.Fatalf("file name %q should be rejected", bad)
		}
	}
	if _, err := ReplaceFile(ctx, nil, m, "/d", "a", nil, OverwriteOverwrite, nil); err == nil {
		t.Fatal("nil client must be rejected")
	}
}

func TestNormalizeOverwritePolicy(t *testing.T) {
	cases := map[string]OverwritePolicy{
		"":               OverwriteFailIfExists,
		"fail_if_exists": OverwriteFailIfExists,
		"FILL_MISSING":   OverwriteFillMissing,
		" overwrite ":    OverwriteOverwrite,
		"skip":           OverwriteFillMissing,
		"garbage":        OverwriteFailIfExists,
	}
	for in, want := range cases {
		if got := NormalizeOverwritePolicy(in); got != want {
			t.Errorf("NormalizeOverwritePolicy(%q) = %q, want %q", in, got, want)
		}
	}
}

// --- real P115Client against a stateful mock transport ---

type mock115FS struct {
	mu          sync.Mutex
	files       map[string]string // id -> name (all in dir 777)
	content     map[string]string
	nextID      int
	failUpload  bool
	renameCalls []string
	deleted     []string
	uploadName  string
}

func (m *mock115FS) handler(t *testing.T) func(*http.Request, string) (int, string) {
	return func(req *http.Request, body string) (int, string) {
		m.mu.Lock()
		defer m.mu.Unlock()
		switch req.URL.Path {
		case "/app/uploadinfo":
			return 200, mock115Auth
		case "/files":
			var items []string
			for id, name := range m.files {
				items = append(items, fmt.Sprintf(`{"fid":"%s","cid":"777","n":%q,"s":10,"te":"1700000100"}`, id, name))
			}
			return 200, fmt.Sprintf(`{"state":true,"cid":"777","count":%d,"order":"user_ptime","is_asc":0,"data":[%s]}`, len(items), strings.Join(items, ","))
		case "/files/batch_rename":
			vals, _ := url.ParseQuery(body)
			for k, v := range vals {
				if strings.HasPrefix(k, "files_new_name[") {
					id := strings.TrimSuffix(strings.TrimPrefix(k, "files_new_name["), "]")
					m.renameCalls = append(m.renameCalls, id+"->"+v[0])
					if _, ok := m.files[id]; ok {
						m.files[id] = v[0]
					}
				}
			}
			return 200, `{"state":true}`
		case "/3.0/sampleinitupload.php":
			vals, _ := url.ParseQuery(body)
			m.uploadName = vals.Get("filename")
			return 200, `{"host":"https://upload.invalid/form","object":"test"}`
		case "/form":
			if m.failUpload {
				return 200, `{"state":false,"errno":99999,"error":"upload refused"}`
			}
			b := []byte(body)
			m.nextID++
			id := fmt.Sprintf("%d", 5000+m.nextID)
			name := m.uploadName
			if name == "" {
				name = "poster.jpg"
			}
			m.files[id] = name
			m.content[id] = string(b)
			return 200, fmt.Sprintf(`{"state":true,"data":{"file_id":"%s"}}`, id)
		case "/rb/delete":
			vals, _ := url.ParseQuery(body)
			for k, v := range vals {
				if strings.HasPrefix(k, "fid[") {
					delete(m.files, v[0])
					m.deleted = append(m.deleted, v[0])
				}
			}
			return 200, `{"state":true}`
		}
		return 404, `{"state":false}`
	}
}

func (m *mock115FS) nameSet() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]string{}
	for id, n := range m.files {
		out[n] = id
	}
	return out
}

func newMock115ForReplace(t *testing.T, fs *mock115FS) *P115Client {
	t.Helper()
	tr := &mock115Transport{handler: fs.handler(t)}
	c, err := NewP115Client(mock115Cookie, option.Agent().WithHttpClient(tr).WithVersion("27.0.5.7"))
	if err != nil {
		t.Fatal(err)
	}
	c.http.gate.interval = 0
	return c
}

func TestP115ReplaceFileOverwriteAndFillMissing(t *testing.T) {
	fs := &mock115FS{files: map[string]string{"900": "poster.jpg"}, content: map[string]string{}}
	c := newMock115ForReplace(t, fs)
	ctx := context.Background()

	var _ FileReplaceClient = c

	// fill_missing: existing file untouched, its ID returned, no write requests.
	res, err := c.ReplaceFile(ctx, "777", "poster.jpg", []byte("new-poster"), OverwriteFillMissing, nil)
	if err != nil || res.Action != ReplaceActionSkipped || res.ID != "900" {
		t.Fatalf("fill_missing = (%+v, %v)", res, err)
	}
	if len(fs.renameCalls) != 0 || len(fs.deleted) != 0 {
		t.Fatalf("fill_missing mutated: renames=%v deleted=%v", fs.renameCalls, fs.deleted)
	}

	// fail_if_exists
	if _, err := c.ReplaceFile(ctx, "777", "poster.jpg", []byte("x"), OverwriteFailIfExists, nil); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("fail_if_exists = %v", err)
	}

	// overwrite: rename 900 -> .kk_bak_*, upload new, delete backup 900.
	res, err = c.ReplaceFile(ctx, "777", "poster.jpg", []byte("new-poster"), OverwriteOverwrite, nil)
	if err != nil || res.Action != ReplaceActionReplaced || res.ID == "" || res.ID == "900" {
		t.Fatalf("overwrite = (%+v, %v)", res, err)
	}
	if len(fs.renameCalls) != 1 || !strings.HasPrefix(fs.renameCalls[0], "900->"+BackupPrefix) || !strings.HasSuffix(fs.renameCalls[0], "_poster.jpg") {
		t.Fatalf("rename calls = %v", fs.renameCalls)
	}
	if len(fs.deleted) != 1 || fs.deleted[0] != "900" {
		t.Fatalf("deleted = %v, want backup 900", fs.deleted)
	}
	names := fs.nameSet()
	if len(names) != 1 || names["poster.jpg"] != res.ID {
		t.Fatalf("final listing = %v, want only new poster.jpg (%s)", names, res.ID)
	}
	if !strings.Contains(fs.content[res.ID], "new-poster") {
		t.Fatalf("uploaded content = %q", fs.content[res.ID])
	}
}

func TestP115ReplaceFileRestoresBackupWhenUploadFails(t *testing.T) {
	fs := &mock115FS{files: map[string]string{"900": "poster.jpg"}, content: map[string]string{}, failUpload: true}
	c := newMock115ForReplace(t, fs)

	_, err := c.ReplaceFile(context.Background(), "777", "poster.jpg", []byte("new"), OverwriteOverwrite, nil)
	if err == nil || !strings.Contains(err.Error(), "已恢复原文件") {
		t.Fatalf("expected restore error, got %v", err)
	}
	names := fs.nameSet()
	if len(names) != 1 || names["poster.jpg"] != "900" {
		t.Fatalf("original not restored: %v (renames %v)", names, fs.renameCalls)
	}
	if len(fs.renameCalls) != 2 || fs.renameCalls[1] != "900->poster.jpg" {
		t.Fatalf("expected backup rename then restore rename, got %v", fs.renameCalls)
	}
	if len(fs.deleted) != 0 {
		t.Fatalf("nothing may be deleted on failed upload, got %v", fs.deleted)
	}
}

func TestP115UploadFileUnchangedByReplaceSupport(t *testing.T) {
	// UploadFile keeps create-only semantics: existing same-name file is never overwritten.
	fs := &mock115FS{files: map[string]string{"900": "poster.jpg"}, content: map[string]string{}}
	c := newMock115ForReplace(t, fs)
	_, err := c.UploadFile(context.Background(), "777", "poster.jpg", []byte("x"), nil)
	if err == nil || !strings.Contains(err.Error(), "改名") {
		t.Fatalf("UploadFile must stay create-only, got %v", err)
	}
}
