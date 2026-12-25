package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// TestHelper7zProcess acts as a real subprocess impersonating `7zz` when GO_WANT_HELPER_7Z=1 is set.
// It supports real ZIP listing (`l -slt`) and extraction (`x -o...`), plus zip-comment directives to
// deterministically test password verification, Zip Slip, symlinks, and slow cancellation on any OS.
func TestHelper7zProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_7Z") != "1" {
		return
	}
	os.Exit(runHelper7z(os.Args))
}

func runHelper7z(osArgs []string) int {
	sep := -1
	for i, a := range osArgs {
		if a == "--" {
			sep = i
			break
		}
	}
	if sep < 0 || sep+1 >= len(osArgs) {
		fmt.Fprintln(os.Stderr, "Error: missing args")
		return 2
	}
	args := osArgs[sep+1:]
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Error: empty command")
		return 2
	}

	subcmd := args[0]
	if subcmd == "i" {
		fmt.Println("7-Zip (z) 24.09 (x64) : Copyright (c) 1999-2024 Igor Pavlov : 2024-11-29")
		return 0
	}

	var password, outDir, archivePath string
	sawBSP1 := false
	sawBD := false
	afterDashDash := false
	for _, a := range args[1:] {
		if !afterDashDash && a == "--" {
			afterDashDash = true
			continue
		}
		if !afterDashDash {
			if a == "-bsp1" {
				sawBSP1 = true
				continue
			}
			if a == "-bd" {
				sawBD = true
				continue
			}
			if strings.HasPrefix(a, "-p") {
				password = a[2:]
				continue
			}
			if strings.HasPrefix(a, "-o") {
				outDir = a[2:]
				continue
			}
			if strings.HasPrefix(a, "-") {
				continue
			}
		}
		if archivePath == "" {
			archivePath = a
		}
	}

	if logFile := os.Getenv("HELPER_7Z_PW_LOG"); logFile != "" {
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%s:%s\n", subcmd, password)
			_ = f.Close()
		}
	}

	if delayMs := os.Getenv("HELPER_7Z_DELAY_MS"); delayMs != "" && subcmd == "x" {
		if d, err := time.ParseDuration(delayMs + "ms"); err == nil {
			time.Sleep(d)
		}
	}

	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: Can not open the file as archive: %v\n", err)
		return 2
	}
	defer zr.Close()

	// Directives encoded in ZIP archive comment:
	//   "PW_HEADER:<secret>"  -> wrong password fails on `l -slt` (simulates -mhe=on 7z/RAR5)
	//   "PW_CONTENT:<secret>" -> `l -slt` succeeds, wrong password fails on `x` (simulates ZIP/RAR)
	//   "SLIP:<badpath>"      -> inject malicious path in `l -slt`
	//   "SYMLINK:<target>"    -> inject symlink entry in `l -slt`
	comment := zr.Comment
	if strings.HasPrefix(comment, "PW_HEADER:") {
		want := strings.TrimPrefix(comment, "PW_HEADER:")
		if password != want {
			fmt.Fprintln(os.Stderr, "ERROR: Can not open encrypted archive. Wrong password?")
			return 2
		}
	}

	switch subcmd {
	case "l":
		fmt.Printf("--\nPath = %s\nType = zip\n\n----------\n", archivePath)
		if strings.HasPrefix(comment, "SLIP:") {
			bad := strings.TrimPrefix(comment, "SLIP:")
			fmt.Printf("Path = %s\nSize = 10\nAttributes = A\n\n", bad)
			return 0
		}
		if strings.HasPrefix(comment, "SYMLINK:") {
			target := strings.TrimPrefix(comment, "SYMLINK:")
			fmt.Printf("Path = link.txt\nSize = 10\nMode = lrwxrwxrwx\nSymbolic Link = %s\n\n", target)
			return 0
		}
		for _, f := range zr.File {
			fmt.Printf("Path = %s\nSize = %d\nAttributes = A\n\n", f.Name, f.UncompressedSize64)
		}
		return 0

	case "x":
		if os.Getenv("HELPER_7Z_REQUIRE_BSP1") == "1" {
			if !sawBSP1 || sawBD {
				fmt.Fprintf(os.Stderr, "ERROR: expected -bsp1 without -bd (sawBSP1=%v, sawBD=%v)\n", sawBSP1, sawBD)
				return 2
			}
		}
		if strings.HasPrefix(comment, "PW_CONTENT:") {
			want := strings.TrimPrefix(comment, "PW_CONTENT:")
			if password != want {
				// Simulate 7zz leaving a partial empty file before failing with wrong password.
				_ = os.MkdirAll(outDir, 0o755)
				_ = os.WriteFile(filepath.Join(outDir, "partial.tmp"), []byte("bad"), 0o644)
				fmt.Fprintln(os.Stderr, "ERROR: Data Error in encrypted file. Wrong password?")
				return 2
			}
		}
		emitProgress := os.Getenv("HELPER_7Z_EMIT_PROGRESS") == "1"
		if emitProgress {
			fmt.Fprint(os.Stdout, "  0%")
			_ = os.Stdout.Sync()
		}
		totalFiles := len(zr.File)
		for idx, f := range zr.File {
			if emitProgress {
				pct := 45
				if totalFiles > 1 {
					pct = ((idx + 1) * 90) / (totalFiles + 1)
					if pct == 0 {
						pct = 45
					}
				}
				fmt.Fprintf(os.Stdout, "\b\b\b\b %2d%% %d - %s", pct, idx+1, f.Name)
				_ = os.Stdout.Sync()
			}
			dst := filepath.Join(outDir, filepath.FromSlash(f.Name))
			if f.FileInfo().IsDir() {
				if err := os.MkdirAll(dst, 0o755); err != nil {
					fmt.Fprintln(os.Stderr, "ERROR:", err)
					return 2
				}
				continue
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				fmt.Fprintln(os.Stderr, "ERROR:", err)
				return 2
			}
			rc, err := f.Open()
			if err != nil {
				fmt.Fprintln(os.Stderr, "ERROR:", err)
				return 2
			}
			out, err := os.Create(dst)
			if err != nil {
				_ = rc.Close()
				fmt.Fprintln(os.Stderr, "ERROR:", err)
				return 2
			}
			_, copyErr := io.Copy(out, rc)
			_ = rc.Close()
			closeErr := out.Close()
			if copyErr != nil || closeErr != nil {
				fmt.Fprintln(os.Stderr, "ERROR: write failed")
				return 2
			}
		}
		if emitProgress {
			fmt.Fprint(os.Stdout, "\r100%\nEverything is Ok\n")
			_ = os.Stdout.Sync()
		}
		return 0

	default:
		fmt.Fprintf(os.Stderr, "ERROR: unsupported command %s\n", subcmd)
		return 2
	}
}

func installHelper7z(t *testing.T, extraEnv ...string) {
	t.Helper()
	origExec := execCommandContext
	origFind := findBinaryFunc
	execCommandContext = func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		cmdArgs := append([]string{"-test.run=^TestHelper7zProcess$", "--"}, args...)
		c := origExec(ctx, os.Args[0], cmdArgs...)
		c.Env = append(os.Environ(), "GO_WANT_HELPER_7Z=1")
		c.Env = append(c.Env, extraEnv...)
		return c
	}
	findBinaryFunc = func() (string, string, error) {
		return "mock-7zz", "7-Zip (z) 24.09 (x64)", nil
	}
	t.Cleanup(func() {
		execCommandContext = origExec
		findBinaryFunc = origFind
	})
}

func makeZipBytes(t *testing.T, files map[string][]byte, comment string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if comment != "" {
		if err := zw.SetComment(comment); err != nil {
			t.Fatalf("SetComment: %v", err)
		}
	}
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("Create %s: %v", name, err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("Write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("Close zip: %v", err)
	}
	return buf.Bytes()
}

func writeZipFile(t *testing.T, dst string, files map[string][]byte, comment string) []byte {
	t.Helper()
	data := makeZipBytes(t, files, comment)
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", dst, err)
	}
	return data
}

func TestIsArchiveName(t *testing.T) {
	yes := []string{
		"movie.zip", "MOVIE.RAR", "pack.7z", "data.tar", "a.gz", "a.tgz",
		"a.bz2", "a.tbz2", "a.xz", "a.txz", "disc.iso", "setup.cab",
		"film.part1.rar", "film.PART02.RAR", "film.r00", "film.r100",
		"film.z01", "film.z99", "film.7z.001", "film.zip.002", "film.rar.003",
		"film.tar.001", "split.001", "split.999",
	}
	for _, name := range yes {
		if !IsArchiveName(name) {
			t.Errorf("IsArchiveName(%q) = false, want true", name)
		}
	}

	no := []string{
		"", "   ", ".", "..", "movie.mp4", "cover.jpg", "sub.srt",
		"readme.txt", "file.000", "file.1000", "noext", ".zip",
	}
	for _, name := range no {
		if IsArchiveName(name) {
			t.Errorf("IsArchiveName(%q) = true, want false", name)
		}
	}
}

func TestResolveVolumeGroup(t *testing.T) {
	mk := func(name string) storage.Entry {
		return storage.Entry{ID: "/inbox/" + name, Name: name, Size: 100}
	}

	t.Run("rar partN from middle part", func(t *testing.T) {
		siblings := []storage.Entry{
			mk("Movie.part10.rar"),
			mk("Movie.part2.rar"),
			mk("Movie.part1.rar"),
			mk("Other.part1.rar"),
			{ID: "/inbox/dir", Name: "Movie.part3.rar", IsDir: true},
		}
		primary, vols, base := ResolveVolumeGroup(mk("Movie.part2.rar"), siblings)
		if primary.Name != "Movie.part1.rar" {
			t.Fatalf("primary = %q, want Movie.part1.rar", primary.Name)
		}
		if base != "Movie" {
			t.Fatalf("base = %q, want Movie", base)
		}
		got := entryNames(vols)
		want := []string{"Movie.part1.rar", "Movie.part2.rar", "Movie.part10.rar"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("volumes = %v, want %v", got, want)
		}
	})

	t.Run("7z numeric split", func(t *testing.T) {
		siblings := []storage.Entry{
			mk("Pack.7z.003"),
			mk("Pack.7z.001"),
			mk("Pack.7z.002"),
			mk("Pack.zip.001"),
		}
		primary, vols, base := ResolveVolumeGroup(mk("Pack.7z.002"), siblings)
		if primary.Name != "Pack.7z.001" || base != "Pack" {
			t.Fatalf("got primary=%q base=%q", primary.Name, base)
		}
		if got := entryNames(vols); !reflect.DeepEqual(got, []string{"Pack.7z.001", "Pack.7z.002", "Pack.7z.003"}) {
			t.Fatalf("volumes = %v", got)
		}
	})

	t.Run("zip plus z01 primary is zip", func(t *testing.T) {
		siblings := []storage.Entry{
			mk("Album.z02"),
			mk("Album.zip"),
			mk("Album.z01"),
			mk("Other.zip"),
		}
		for _, target := range []storage.Entry{mk("Album.z02"), mk("Album.zip")} {
			primary, vols, base := ResolveVolumeGroup(target, siblings)
			if primary.Name != "Album.zip" || base != "Album" {
				t.Fatalf("target=%q -> primary=%q base=%q", target.Name, primary.Name, base)
			}
			if got := entryNames(vols); !reflect.DeepEqual(got, []string{"Album.z01", "Album.z02", "Album.zip"}) {
				t.Fatalf("target=%q -> volumes=%v", target.Name, got)
			}
		}
	})

	t.Run("legacy rar plus r00 primary is rar", func(t *testing.T) {
		siblings := []storage.Entry{
			mk("Old.r01"),
			mk("Old.r00"),
			mk("Old.rar"),
		}
		for _, target := range []storage.Entry{mk("Old.r01"), mk("Old.rar")} {
			primary, vols, base := ResolveVolumeGroup(target, siblings)
			if primary.Name != "Old.rar" || base != "Old" {
				t.Fatalf("target=%q -> primary=%q base=%q", target.Name, primary.Name, base)
			}
			if got := entryNames(vols); !reflect.DeepEqual(got, []string{"Old.rar", "Old.r00", "Old.r01"}) {
				t.Fatalf("target=%q -> volumes=%v", target.Name, got)
			}
		}
	})

	t.Run("generic numeric 001 002", func(t *testing.T) {
		siblings := []storage.Entry{
			mk("Raw.002"),
			mk("Raw.001"),
			mk("Raw.003"),
		}
		primary, vols, base := ResolveVolumeGroup(mk("Raw.002"), siblings)
		if primary.Name != "Raw.001" || base != "Raw" {
			t.Fatalf("got primary=%q base=%q", primary.Name, base)
		}
		if got := entryNames(vols); !reflect.DeepEqual(got, []string{"Raw.001", "Raw.002", "Raw.003"}) {
			t.Fatalf("volumes = %v", got)
		}
	})

	t.Run("disguised mp4 forced single file", func(t *testing.T) {
		target := mk("secret.mp4")
		primary, vols, base := ResolveVolumeGroup(target, []storage.Entry{target, mk("other.zip")})
		if primary.Name != "secret.mp4" || len(vols) != 1 || base != "secret" {
			t.Fatalf("got primary=%q len=%d base=%q", primary.Name, len(vols), base)
		}
	})

	t.Run("DefaultDestDir", func(t *testing.T) {
		if got := DefaultDestDir("/115/inbox/", "My Movie"); got != "/115/inbox/My Movie" {
			t.Fatalf("DefaultDestDir = %q", got)
		}
		if got := DefaultDestDir("/", "a/b"); got != "/a_b" {
			t.Fatalf("DefaultDestDir sanitize = %q", got)
		}
		if got := DefaultDestDir("12345", "Pack"); got != "12345/Pack" {
			t.Fatalf("DefaultDestDir numeric = %q", got)
		}
	})
}

func entryNames(entries []storage.Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name
	}
	return out
}

func TestFreeSpaceBytes(t *testing.T) {
	dir := t.TempDir()
	free, err := FreeSpaceBytes(dir)
	if err != nil {
		t.Fatalf("FreeSpaceBytes(%q) err = %v", dir, err)
	}
	if free == 0 {
		t.Fatalf("FreeSpaceBytes(%q) = 0, want > 0", dir)
	}
	// Non-existent nested child should walk up to nearest existing parent.
	nested := filepath.Join(dir, "does", "not", "exist", "yet")
	freeNested, err := FreeSpaceBytes(nested)
	if err != nil || freeNested == 0 {
		t.Fatalf("FreeSpaceBytes(nested) = (%d, %v), want >0, nil", freeNested, err)
	}
}

func TestExtractArchivePasswordOrderAndWrongPassword(t *testing.T) {
	pwLog := filepath.Join(t.TempDir(), "pw.log")
	installHelper7z(t, "HELPER_7Z_PW_LOG="+pwLog)

	zipPath := filepath.Join(t.TempDir(), "encrypted.zip")
	writeZipFile(t, zipPath, map[string][]byte{
		"movie.mp4": []byte("video-payload"),
	}, "PW_CONTENT:book2")

	outDir := filepath.Join(t.TempDir(), "out")
	passwords := buildRunPasswords("temp-wrong", []string{"book1", "book2", "book1"})
	usedPw, err := ExtractArchive(context.Background(), "mock-7zz", zipPath, outDir, passwords, 0, nil)
	if err != nil {
		t.Fatalf("ExtractArchive err = %v", err)
	}
	if usedPw != "book2" {
		t.Fatalf("usedPw = %q, want book2", usedPw)
	}
	// Verify partial file from failed attempts was cleaned before successful extract.
	if _, err := os.Stat(filepath.Join(outDir, "partial.tmp")); !os.IsNotExist(err) {
		t.Fatalf("partial.tmp should have been cleaned between retries")
	}
	gotBytes, err := os.ReadFile(filepath.Join(outDir, "movie.mp4"))
	if err != nil || string(gotBytes) != "video-payload" {
		t.Fatalf("extracted movie.mp4 = (%q, %v)", string(gotBytes), err)
	}

	// Verify exact password trial sequence: temp-wrong -> "" -> book1 -> book2.
	rawLog, err := os.ReadFile(pwLog)
	if err != nil {
		t.Fatalf("read pw log: %v", err)
	}
	var triedX []string
	for _, line := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
		if strings.HasPrefix(line, "x:") {
			triedX = append(triedX, strings.TrimPrefix(line, "x:"))
		}
	}
	wantOrder := []string{"temp-wrong", "", "book1", "book2"}
	if !reflect.DeepEqual(triedX, wantOrder) {
		t.Fatalf("password try order = %v, want %v", triedX, wantOrder)
	}

	// Test header-encrypted archive with all wrong passwords returns ErrWrongPassword.
	hdrZip := filepath.Join(t.TempDir(), "hdr_enc.zip")
	writeZipFile(t, hdrZip, map[string][]byte{"a.mp4": []byte("x")}, "PW_HEADER:real-secret")
	_, err = ExtractArchive(context.Background(), "mock-7zz", hdrZip, filepath.Join(t.TempDir(), "out2"), []string{"wrong1", "", "wrong2"}, 0, nil)
	if !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("err = %v, want ErrWrongPassword", err)
	}
}

func TestExtractArchiveSecurityZipSlipAndSymlink(t *testing.T) {
	installHelper7z(t)

	for _, tc := range []struct {
		name    string
		comment string
	}{
		{"zip slip relative", "SLIP:../../evil.txt"},
		{"zip slip nested", "SLIP:subdir/../../evil.txt"},
		{"absolute unix path", "SLIP:/etc/passwd"},
		{"absolute windows drive", `SLIP:C:\Windows\evil.dll`},
		{"symlink entry", "SYMLINK:/etc/shadow"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			zipPath := filepath.Join(t.TempDir(), "evil.zip")
			writeZipFile(t, zipPath, map[string][]byte{"safe.txt": []byte("ok")}, tc.comment)
			outDir := filepath.Join(t.TempDir(), "out")
			_, err := ExtractArchive(context.Background(), "mock-7zz", zipPath, outDir, nil, 0, nil)
			if !errors.Is(err, ErrUnsafeArchive) {
				t.Fatalf("%s: err = %v, want ErrUnsafeArchive", tc.name, err)
			}
			// Ensure nothing was extracted into outDir.
			entries, _ := os.ReadDir(outDir)
			if len(entries) > 0 {
				t.Fatalf("%s: outDir should remain empty, got %d entries", tc.name, len(entries))
			}
		})
	}
}

func TestExtractArchiveNestedDepthLimit(t *testing.T) {
	installHelper7z(t)

	// Build 3-layer nested zip: outer.zip -> layer1.zip -> layer2.zip -> deep.mp4
	layer2Bytes := makeZipBytes(t, map[string][]byte{"deep.mp4": []byte("deep-video")}, "")
	layer1Bytes := makeZipBytes(t, map[string][]byte{"layer2.zip": layer2Bytes}, "")
	outerPath := filepath.Join(t.TempDir(), "outer.zip")
	writeZipFile(t, outerPath, map[string][]byte{"layer1.zip": layer1Bytes}, "")

	// maxNestedDepth = 1: layer1.zip is extracted & removed, layer2.zip stays unextracted.
	out1 := filepath.Join(t.TempDir(), "out1")
	if _, err := ExtractArchive(context.Background(), "mock-7zz", outerPath, out1, nil, 1, nil); err != nil {
		t.Fatalf("depth=1 err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(out1, "layer1.zip")); !os.IsNotExist(err) {
		t.Fatalf("layer1.zip should be removed after nested extraction")
	}
	if _, err := os.Stat(filepath.Join(out1, "layer1", "layer2.zip")); err != nil {
		t.Fatalf("layer2.zip should remain untouched at depth=1: %v", err)
	}

	// maxNestedDepth = 2: both layer1.zip and layer2.zip are extracted, deep.mp4 is present.
	out2 := filepath.Join(t.TempDir(), "out2")
	if _, err := ExtractArchive(context.Background(), "mock-7zz", outerPath, out2, nil, 2, nil); err != nil {
		t.Fatalf("depth=2 err = %v", err)
	}
	deepData, err := os.ReadFile(filepath.Join(out2, "layer1", "layer2", "deep.mp4"))
	if err != nil || string(deepData) != "deep-video" {
		t.Fatalf("deep.mp4 = (%q, %v), want deep-video", string(deepData), err)
	}

	// Hard cap clamp check.
	if got := clampNestedDepth(99); got != MaxHardNestedDepth {
		t.Fatalf("clampNestedDepth(99) = %d, want %d", got, MaxHardNestedDepth)
	}
}

func TestExtractArchiveContextCancel(t *testing.T) {
	installHelper7z(t, "HELPER_7Z_DELAY_MS=3000")

	zipPath := filepath.Join(t.TempDir(), "slow.zip")
	writeZipFile(t, zipPath, map[string][]byte{"a.mp4": []byte("abc")}, "")

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	_, err := ExtractArchive(ctx, "mock-7zz", zipPath, filepath.Join(t.TempDir(), "out"), nil, 0, nil)
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation error, got %v", err)
	}
}

// mockStreamClient simulates a CD2-like storage backend with HTTP downloads and streaming uploads.
type mockStreamClient struct {
	mu               sync.Mutex
	entries          map[string][]storage.Entry
	downloadURLs     map[string]string
	uploaded         map[string][]byte
	deletedIDs       []string
	failUploadOn     string
	dirsCreated      []string
	uploadChunkSize  int
	uploadChunkDelay time.Duration
}

func newMockStreamClient() *mockStreamClient {
	return &mockStreamClient{
		entries:      make(map[string][]storage.Entry),
		downloadURLs: make(map[string]string),
		uploaded:     make(map[string][]byte),
	}
}

func (m *mockStreamClient) BackendName() string { return config.BackendCD2 }
func (m *mockStreamClient) TestConnection(context.Context) error { return nil }
func (m *mockStreamClient) ResolveDir(_ context.Context, ref string) (string, error) {
	if strings.TrimSpace(ref) == "" {
		return "/", nil
	}
	return path.Clean("/" + strings.TrimPrefix(ref, "/")), nil
}
func (m *mockStreamClient) ListDir(_ context.Context, dirID string) ([]storage.Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]storage.Entry(nil), m.entries[dirID]...), nil
}
func (m *mockStreamClient) Mkdir(_ context.Context, parentID, name string, _ *storage.Pacer) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	full := path.Join(parentID, name)
	m.dirsCreated = append(m.dirsCreated, full)
	m.entries[parentID] = append(m.entries[parentID], storage.Entry{ID: full, Name: name, IsDir: true})
	return full, nil
}
func (m *mockStreamClient) Rename(context.Context, string, string, *storage.Pacer) error { return nil }
func (m *mockStreamClient) Move(context.Context, string, string, *storage.Pacer) error   { return nil }
func (m *mockStreamClient) Delete(_ context.Context, ids []string, _ *storage.Pacer, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deletedIDs = append(m.deletedIDs, ids...)
	return nil
}
func (m *mockStreamClient) GetDownloadSource(_ context.Context, fileID string, _ storage.DownloadOptions) (*storage.DownloadSource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.downloadURLs[fileID]
	if !ok {
		return nil, fmt.Errorf("missing download URL for %s", fileID)
	}
	return &storage.DownloadSource{
		URL:     u,
		Headers: map[string]string{"X-Test-Auth": "ok"},
	}, nil
}
func (m *mockStreamClient) DownloadBytes(context.Context, string, int64, storage.DownloadOptions) ([]byte, error) {
	return nil, errors.New("not implemented")
}
func (m *mockStreamClient) UploadStream(_ context.Context, parentDirID, fileName string, r io.Reader, _ *storage.Pacer) (string, int64, error) {
	var data []byte
	var err error
	if m.uploadChunkSize > 0 {
		var buf bytes.Buffer
		chunk := make([]byte, m.uploadChunkSize)
		for {
			n, rerr := r.Read(chunk)
			if n > 0 {
				buf.Write(chunk[:n])
				if m.uploadChunkDelay > 0 {
					time.Sleep(m.uploadChunkDelay)
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				err = rerr
				break
			}
		}
		data = buf.Bytes()
	} else {
		data, err = io.ReadAll(r)
	}
	if err != nil {
		return "", 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failUploadOn != "" && fileName == m.failUploadOn {
		return "", 0, errors.New("simulated upload error")
	}
	dst := path.Join(parentDirID, fileName)
	m.uploaded[dst] = data
	return dst, int64(len(data)), nil
}

func TestRunStreamingDownloadFilterUploadAndDelete(t *testing.T) {
	installHelper7z(t)

	videoBytes := bytes.Repeat([]byte("V"), 2*1024*1024) // 2 MB (>= 1 MB MinVideoMB)
	smallVideo := bytes.Repeat([]byte("s"), 64*1024)     // 64 KB (< 1 MB MinVideoMB -> filtered)
	subBytes := []byte("1\n00:00:01,000 --> 00:00:02,000\nHello\n")
	adBytes := []byte("buy now!")
	zipData := makeZipBytes(t, map[string][]byte{
		"Movie/main.mp4":      videoBytes,
		"Movie/sample.mp4":    smallVideo,
		"Movie/sub/chs.srt":   subBytes,
		"Movie/ad_readme.txt": adBytes,
	}, "")

	var authHeaderSeen bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Auth") == "ok" {
			authHeaderSeen = true
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(zipData)
	}))
	defer srv.Close()

	client := newMockStreamClient()
	target := storage.Entry{ID: "/inbox/Movie.zip", Name: "Movie.zip", Size: int64(len(zipData))}
	client.entries["/inbox"] = []storage.Entry{target}
	client.downloadURLs[target.ID] = srv.URL + "/Movie.zip"

	tempRoot := filepath.Join(t.TempDir(), "extract-tmp")
	cfg := config.DefaultConfig()
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.ExtractTempDir = tempRoot

	var phases []string
	var sawUploadProgress bool
	res, err := Run(context.Background(), RunRequest{
		Client:       client,
		Cfg:          cfg,
		ParentRef:    "/inbox",
		Target:       target,
		OnlyMedia:    true,
		DeleteSource: true,
		OnProgress: func(p Progress) {
			phases = append(phases, p.Phase)
			if p.Phase == "uploading" && p.BytesDone > 0 {
				sawUploadProgress = true
			}
		},
	})
	if err != nil {
		t.Fatalf("Run err = %v", err)
	}
	if !authHeaderSeen {
		t.Fatalf("expected custom download header to be forwarded")
	}
	if !sawUploadProgress {
		t.Fatalf("expected streaming upload progress callback with BytesDone > 0")
	}
	if res.DestDir != "/inbox/Movie" {
		t.Fatalf("DestDir = %q, want /inbox/Movie", res.DestDir)
	}
	if res.ExtractedFiles != 4 || res.UploadedFiles != 2 || res.FilteredFiles != 2 {
		t.Fatalf("unexpected counts: %+v", res)
	}
	if !res.DeletedSource || !reflect.DeepEqual(client.deletedIDs, []string{"/inbox/Movie.zip"}) {
		t.Fatalf("DeleteSource failed: deleted=%v ids=%v", res.DeletedSource, client.deletedIDs)
	}
	// Verify redundant wrapper folder "Movie/" was cleanly unwrapped, preserving "sub/chs.srt".
	if !bytes.Equal(client.uploaded["/inbox/Movie/main.mp4"], videoBytes) {
		t.Fatalf("uploaded main.mp4 mismatch")
	}
	if !bytes.Equal(client.uploaded["/inbox/Movie/sub/chs.srt"], subBytes) {
		t.Fatalf("uploaded chs.srt mismatch")
	}
	if _, ok := client.uploaded["/inbox/Movie/ad_readme.txt"]; ok {
		t.Fatalf("ad_readme.txt should have been filtered")
	}
	if _, ok := client.uploaded["/inbox/Movie/sample.mp4"]; ok {
		t.Fatalf("sample.mp4 (< MinVideoMB) should have been filtered")
	}

	// Temp working directory inside tempRoot must be 100% cleaned up.
	leftovers, err := os.ReadDir(tempRoot)
	if err != nil {
		t.Fatalf("ReadDir(tempRoot): %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("expected tempRoot to be empty after Run, got %d leftovers", len(leftovers))
	}
}

func TestRunFailureDoesNotDeleteSourceAndCleansTemp(t *testing.T) {
	installHelper7z(t)

	zipData := makeZipBytes(t, map[string][]byte{
		"a.mp4": bytes.Repeat([]byte("A"), 1024),
		"b.mp4": bytes.Repeat([]byte("B"), 1024),
	}, "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(zipData)
	}))
	defer srv.Close()

	client := newMockStreamClient()
	client.failUploadOn = "b.mp4"
	target := storage.Entry{ID: "/inbox/Pack.zip", Name: "Pack.zip", Size: int64(len(zipData))}
	client.entries["/inbox"] = []storage.Entry{target}
	client.downloadURLs[target.ID] = srv.URL + "/Pack.zip"

	tempRoot := filepath.Join(t.TempDir(), "extract-tmp")
	cfg := config.DefaultConfig()
	cfg.Engine.ExtractTempDir = tempRoot

	_, err := Run(context.Background(), RunRequest{
		Client:       client,
		Cfg:          cfg,
		ParentRef:    "/inbox",
		Target:       target,
		DeleteSource: true,
	})
	if err == nil {
		t.Fatalf("expected upload failure error, got nil")
	}
	if len(client.deletedIDs) != 0 {
		t.Fatalf("source archive must NOT be deleted on failure, got deleted=%v", client.deletedIDs)
	}
	leftovers, _ := os.ReadDir(tempRoot)
	if len(leftovers) != 0 {
		t.Fatalf("expected tempRoot to be cleaned on failure, got %d leftovers", len(leftovers))
	}
}

func TestRunInsufficientDiskSpaceBlocked(t *testing.T) {
	installHelper7z(t)

	origFree := freeSpaceFunc
	freeSpaceFunc = func(string) (uint64, error) {
		return 100 << 20, nil // Only 100 MB free
	}
	t.Cleanup(func() { freeSpaceFunc = origFree })

	client := newMockStreamClient()
	target := storage.Entry{ID: "/inbox/Huge.zip", Name: "Huge.zip", Size: 500 << 20} // 500 MB -> needs ~1.05 GB
	client.entries["/inbox"] = []storage.Entry{target}
	client.downloadURLs[target.ID] = "http://127.0.0.1:1/never-fetched"

	cfg := config.DefaultConfig()
	cfg.Engine.ExtractTempDir = filepath.Join(t.TempDir(), "tmp")

	_, err := Run(context.Background(), RunRequest{
		Client:    client,
		Cfg:       cfg,
		ParentRef: "/inbox",
		Target:    target,
	})
	if !errors.Is(err, ErrInsufficientSpace) {
		t.Fatalf("err = %v, want ErrInsufficientSpace", err)
	}
}

func TestRunLocalClientDirectReadAndMove(t *testing.T) {
	installHelper7z(t)

	root := t.TempDir()
	inboxDir := filepath.Join(root, "inbox")
	if err := os.MkdirAll(inboxDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	zipPath := filepath.Join(inboxDir, "LocalPack.zip")
	writeZipFile(t, zipPath, map[string][]byte{
		"video.mp4": []byte("local-video-data"),
		"notes.srt": []byte("subtitle-data"),
	}, "")

	localClient, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}

	tempRoot := filepath.Join(t.TempDir(), "tmp")
	cfg := config.DefaultConfig()
	cfg.Engine.MinVideoMB = 0
	cfg.Engine.ExtractTempDir = tempRoot

	res, err := Run(context.Background(), RunRequest{
		Client:       localClient,
		Cfg:          cfg,
		ParentRef:    "/inbox",
		Target:       storage.Entry{ID: "/inbox/LocalPack.zip", Name: "LocalPack.zip"},
		OnlyMedia:    true,
		DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Run(LocalClient) err = %v", err)
	}
	if res.UploadedFiles != 2 || !res.DeletedSource {
		t.Fatalf("unexpected LocalClient result: %+v", res)
	}
	gotVideo, err := os.ReadFile(filepath.Join(inboxDir, "LocalPack", "video.mp4"))
	if err != nil || string(gotVideo) != "local-video-data" {
		t.Fatalf("extracted local video = (%q, %v)", string(gotVideo), err)
	}
	if _, err := os.Stat(zipPath); !os.IsNotExist(err) {
		t.Fatalf("expected original LocalPack.zip to be deleted")
	}
}

func TestInspectCapabilities(t *testing.T) {
	installHelper7z(t)

	caps := InspectCapabilities(t.TempDir(), []string{"pw1", "", "pw2", "pw1"}, 9)
	if !caps.Available || caps.Binary != "mock-7zz" || !strings.Contains(caps.Version, "24.09") {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
	if caps.PasswordsCount != 2 {
		t.Fatalf("PasswordsCount = %d, want 2", caps.PasswordsCount)
	}
	if caps.MaxNestedDepth != MaxHardNestedDepth {
		t.Fatalf("MaxNestedDepth = %d, want %d", caps.MaxNestedDepth, MaxHardNestedDepth)
	}
	if caps.FreeBytes == 0 {
		t.Fatalf("expected FreeBytes > 0")
	}
}

func TestRunOnlyMediaFiltersAllDoesNotDeleteSource(t *testing.T) {
	installHelper7z(t)

	zipData := makeZipBytes(t, map[string][]byte{
		"tiny.mp4":  []byte("too-small"),
		"cover.jpg": []byte("jpeg"),
		"ad.txt":    []byte("promo"),
	}, "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(zipData)
	}))
	defer srv.Close()

	client := newMockStreamClient()
	target := storage.Entry{ID: "/inbox/OnlyAds.zip", Name: "OnlyAds.zip", Size: int64(len(zipData))}
	client.entries["/inbox"] = []storage.Entry{target}
	client.downloadURLs[target.ID] = srv.URL + "/OnlyAds.zip"

	cfg := config.DefaultConfig()
	cfg.Engine.MinVideoMB = 10
	cfg.Engine.ExtractTempDir = filepath.Join(t.TempDir(), "tmp")

	_, err := Run(context.Background(), RunRequest{
		Client:       client,
		Cfg:          cfg,
		ParentRef:    "/inbox",
		Target:       target,
		OnlyMedia:    true,
		DeleteSource: true,
	})
	if err == nil || !strings.Contains(err.Error(), "仅保留媒体") {
		t.Fatalf("expected OnlyMedia empty error, got %v", err)
	}
	if len(client.deletedIDs) != 0 {
		t.Fatalf("source must not be deleted when all files filtered, got %v", client.deletedIDs)
	}
}

func TestRunForceArchiveDisguisedMP4(t *testing.T) {
	installHelper7z(t)

	root := t.TempDir()
	inboxDir := filepath.Join(root, "inbox")
	if err := os.MkdirAll(inboxDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	writeZipFile(t, filepath.Join(inboxDir, "disguised.mp4"), map[string][]byte{
		"real.mkv": []byte("real-mkv-stream"),
	}, "")

	localClient, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	cfg := config.DefaultConfig()
	cfg.Engine.MinVideoMB = 0
	cfg.Engine.ExtractTempDir = filepath.Join(t.TempDir(), "tmp")

	target := storage.Entry{ID: "/inbox/disguised.mp4", Name: "disguised.mp4"}

	// Without ForceArchive, .mp4 must be rejected.
	if _, err := Run(context.Background(), RunRequest{
		Client:    localClient,
		Cfg:       cfg,
		ParentRef: "/inbox",
		Target:    target,
	}); err == nil {
		t.Fatalf("expected error when ForceArchive=false on .mp4")
	}

	// With ForceArchive=true, disguised .mp4 extracts cleanly.
	res, err := Run(context.Background(), RunRequest{
		Client:       localClient,
		Cfg:          cfg,
		ParentRef:    "/inbox",
		Target:       target,
		ForceArchive: true,
	})
	if err != nil {
		t.Fatalf("ForceArchive=true err = %v", err)
	}
	if res.UploadedFiles != 1 {
		t.Fatalf("UploadedFiles = %d, want 1", res.UploadedFiles)
	}
	got, err := os.ReadFile(filepath.Join(inboxDir, "disguised", "real.mkv"))
	if err != nil || string(got) != "real-mkv-stream" {
		t.Fatalf("extracted disguised real.mkv = (%q, %v)", string(got), err)
	}
}

func TestRunMultiVolumeDownloadsAndDeletesAllVolumes(t *testing.T) {
	installHelper7z(t)

	// Primary volume is valid ZIP for mock helper; second volume is a dummy sibling part.
	part1Data := makeZipBytes(t, map[string][]byte{"episode.mp4": []byte("episode-data")}, "")
	part2Data := []byte("volume-2-tail-bytes")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Show.zip.001":
			_, _ = w.Write(part1Data)
		case "/Show.zip.002":
			_, _ = w.Write(part2Data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := newMockStreamClient()
	v1 := storage.Entry{ID: "/inbox/Show.zip.001", Name: "Show.zip.001", Size: int64(len(part1Data))}
	v2 := storage.Entry{ID: "/inbox/Show.zip.002", Name: "Show.zip.002", Size: int64(len(part2Data))}
	client.entries["/inbox"] = []storage.Entry{v1, v2}
	client.downloadURLs[v1.ID] = srv.URL + "/Show.zip.001"
	client.downloadURLs[v2.ID] = srv.URL + "/Show.zip.002"

	cfg := config.DefaultConfig()
	cfg.Engine.MinVideoMB = 0
	cfg.Engine.ExtractTempDir = filepath.Join(t.TempDir(), "tmp")

	// Start from volume 2 with empty Siblings -> Runner must auto-list ParentRef and resolve both volumes!
	res, err := Run(context.Background(), RunRequest{
		Client:       client,
		Cfg:          cfg,
		ParentRef:    "/inbox",
		Target:       v2,
		DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("multi-volume Run err = %v", err)
	}
	if res.VolumesCount != 2 || res.UploadedFiles != 1 || !res.DeletedSource {
		t.Fatalf("unexpected multi-volume result: %+v", res)
	}
	if !reflect.DeepEqual(client.deletedIDs, []string{"/inbox/Show.zip.001", "/inbox/Show.zip.002"}) {
		t.Fatalf("deletedIDs = %v, want both volumes", client.deletedIDs)
	}
	if string(client.uploaded["/inbox/Show/episode.mp4"]) != "episode-data" {
		t.Fatalf("uploaded episode.mp4 mismatch")
	}
}

func TestFindBinaryEnvOverrideMissing(t *testing.T) {
	t.Setenv(envSevenZipBin, filepath.Join(t.TempDir(), "definitely-missing-7zz"))
	_, _, err := FindBinary()
	if !errors.Is(err, ErrBinaryMissing) {
		t.Fatalf("FindBinary with missing KURAKEEP_7Z_BIN = %v, want ErrBinaryMissing", err)
	}
}

func TestParseSevenZipProgressLine(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		wantPct  int
		wantFile string
		wantOK   bool
	}{
		{name: "zero percent", input: "  0%", wantPct: 0, wantFile: "", wantOK: true},
		{name: "count and file", input: " 42% 1 - foo.mp4", wantPct: 42, wantFile: "foo.mp4", wantOK: true},
		{name: "subdir without count", input: " 85% - dir/bar.mkv", wantPct: 85, wantFile: "dir/bar.mkv", wantOK: true},
		{name: "hundred percent", input: "100%", wantPct: 100, wantFile: "", wantOK: true},
		{name: "backspace overwrite latest frame", input: "  0%\b\b\b\b    \b\b\b\b 42% 1 - foo.mp4\b\b\b\b", wantPct: 42, wantFile: "foo.mp4", wantOK: true},
		{name: "carriage return overwrite", input: "  0%\r 67% 3 - folder/sub/ep - 01.mp4", wantPct: 67, wantFile: "folder/sub/ep - 01.mp4", wantOK: true},
		{name: "count only without filename", input: " 55% 12", wantPct: 55, wantFile: "", wantOK: true},
		{name: "trailing dash without filename", input: " 42% 1 - ", wantPct: 42, wantFile: "", wantOK: true},
		{name: "plain banner log", input: "7-Zip (z) 24.09 (x64) : Copyright (c) 1999-2024 Igor Pavlov", wantOK: false},
		{name: "everything ok log", input: "Everything is Ok", wantOK: false},
		{name: "error line", input: "ERROR: Data Error in encrypted file. Wrong password?", wantOK: false},
		{name: "percent in prose", input: "50% of memory used", wantOK: false},
		{name: "out of range percent", input: "105% - fake.mp4", wantOK: false},
		{name: "empty line", input: "   ", wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotPct, gotFile, gotOK := parseSevenZipProgressLine(tc.input)
			if gotOK != tc.wantOK || gotPct != tc.wantPct || gotFile != tc.wantFile {
				t.Fatalf("parseSevenZipProgressLine(%q) = (%d, %q, %v), want (%d, %q, %v)",
					tc.input, gotPct, gotFile, gotOK, tc.wantPct, tc.wantFile, tc.wantOK)
			}
		})
	}
}

func TestExtractArchiveWithProgressStreamingAndRetry(t *testing.T) {
	installHelper7z(t, "HELPER_7Z_EMIT_PROGRESS=1", "HELPER_7Z_REQUIRE_BSP1=1")

	zipPath := filepath.Join(t.TempDir(), "progress.zip")
	writeZipFile(t, zipPath, map[string][]byte{
		"folder/video.mp4": []byte("streamed-video-content"),
	}, "PW_CONTENT:right-pw")

	type progressEvent struct {
		pct  int
		has  bool
		msg  string
		file string
	}
	var events []progressEvent

	outDir := filepath.Join(t.TempDir(), "out")
	usedPw, err := ExtractArchiveWithProgress(
		context.Background(),
		"mock-7zz",
		zipPath,
		outDir,
		[]string{"wrong-pw", "right-pw"},
		0,
		func(percent int, hasPercent bool, msg string, currentFile string) {
			events = append(events, progressEvent{pct: percent, has: hasPercent, msg: msg, file: currentFile})
		},
	)
	if err != nil {
		t.Fatalf("ExtractArchiveWithProgress err = %v", err)
	}
	if usedPw != "right-pw" {
		t.Fatalf("usedPw = %q, want right-pw", usedPw)
	}
	if _, err := os.Stat(filepath.Join(outDir, "partial.tmp")); !os.IsNotExist(err) {
		t.Fatalf("partial.tmp should be removed on wrong password retry")
	}
	gotData, err := os.ReadFile(filepath.Join(outDir, "folder", "video.mp4"))
	if err != nil || string(gotData) != "streamed-video-content" {
		t.Fatalf("extracted video.mp4 = (%q, %v)", string(gotData), err)
	}

	var sawZero, sawMid, sawHundred, sawRetryMsg bool
	for _, ev := range events {
		if strings.Contains(ev.msg, "尝试第 2 个密码") {
			sawRetryMsg = true
		}
		if !ev.has {
			continue
		}
		if ev.pct == 0 {
			sawZero = true
		}
		if ev.pct == 45 && ev.file == "folder/video.mp4" && strings.Contains(ev.msg, "video.mp4") {
			sawMid = true
		}
		if ev.pct == 100 {
			sawHundred = true
		}
	}
	if !sawRetryMsg || !sawZero || !sawMid || !sawHundred {
		t.Fatalf("missing expected progress milestones (retry=%v zero=%v mid=%v hundred=%v), events=%+v",
			sawRetryMsg, sawZero, sawMid, sawHundred, events)
	}
}

func TestRunStreamingUploadAndThreePhaseProgress(t *testing.T) {
	installHelper7z(t, "HELPER_7Z_EMIT_PROGRESS=1", "HELPER_7Z_REQUIRE_BSP1=1")

	origInterval := progressEmitInterval
	progressEmitInterval = 5 * time.Millisecond
	t.Cleanup(func() { progressEmitInterval = origInterval })

	videoSize := 512 * 1024 // 512 KB, uploaded in 64 KB chunks with delay to trigger multiple live progress ticks
	videoPayload := bytes.Repeat([]byte("M"), videoSize)
	zipData := makeZipBytes(t, map[string][]byte{
		"folder/video.mp4": videoPayload,
	}, "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		// Stream download in chunks too so downloading progress emits intermediate percentages.
		for off := 0; off < len(zipData); off += 4096 {
			end := off + 4096
			if end > len(zipData) {
				end = len(zipData)
			}
			_, _ = w.Write(zipData[off:end])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			time.Sleep(2 * time.Millisecond)
		}
	}))
	defer srv.Close()

	client := newMockStreamClient()
	client.uploadChunkSize = 64 * 1024
	client.uploadChunkDelay = 10 * time.Millisecond

	target := storage.Entry{ID: "/inbox/StreamPack.zip", Name: "StreamPack.zip", Size: int64(len(zipData))}
	client.entries["/inbox"] = []storage.Entry{target}
	client.downloadURLs[target.ID] = srv.URL + "/StreamPack.zip"

	cfg := config.DefaultConfig()
	cfg.Engine.MinVideoMB = 0
	cfg.Engine.ExtractTempDir = filepath.Join(t.TempDir(), "tmp")

	var mu sync.Mutex
	var events []Progress
	res, err := Run(context.Background(), RunRequest{
		Client:       client,
		Cfg:          cfg,
		ParentRef:    "/inbox",
		Target:       target,
		DeleteSource: true,
		OnProgress: func(p Progress) {
			mu.Lock()
			events = append(events, p)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("Run err = %v", err)
	}
	if res.UploadedBytes != int64(videoSize) || !res.DeletedSource {
		t.Fatalf("unexpected RunResult: %+v", res)
	}

	var dlEvents, extEvents, upEvents, cleanEvents []Progress
	for _, ev := range events {
		switch ev.Phase {
		case "downloading":
			dlEvents = append(dlEvents, ev)
		case "extracting":
			extEvents = append(extEvents, ev)
		case "uploading":
			upEvents = append(upEvents, ev)
		case "cleaning":
			cleanEvents = append(cleanEvents, ev)
		}
	}

	// 1. Downloading assertions: HasPercent=true, DirectLocal=false, reaches 100% and full bytes.
	if len(dlEvents) < 2 {
		t.Fatalf("expected downloading progress events, got %d", len(dlEvents))
	}
	lastDL := dlEvents[len(dlEvents)-1]
	if !lastDL.HasPercent || lastDL.Percent != 100 || lastDL.DirectLocal || lastDL.BytesDone != int64(len(zipData)) {
		t.Fatalf("unexpected final download progress: %+v", lastDL)
	}

	// 2. Extracting assertions: streaming 45% + file name update + DirectLocal=false.
	var sawExtMid bool
	for _, ev := range extEvents {
		if !ev.HasPercent || ev.DirectLocal {
			t.Fatalf("unexpected extracting progress flags: %+v", ev)
		}
		if ev.Percent == 45 && ev.Current == "video.mp4" && strings.Contains(ev.Message, "正在解压 (45%): video.mp4") {
			sawExtMid = true
		}
	}
	if !sawExtMid {
		t.Fatalf("expected extracting 45%% progress with video.mp4, got %+v", extEvents)
	}

	// 3. Uploading assertions: monotonic increasing BytesDone with intermediate chunks, HasPercent=true, reaches 100%.
	var sawIntermediateUpload bool
	var prevBytes int64 = -1
	var prevPct int = -1
	for _, ev := range upEvents {
		if !ev.HasPercent || ev.DirectLocal || ev.BytesTotal != int64(videoSize) {
			t.Fatalf("unexpected uploading progress metadata: %+v", ev)
		}
		if ev.BytesDone < prevBytes {
			t.Fatalf("uploading BytesDone regressed: %d < %d", ev.BytesDone, prevBytes)
		}
		if ev.Percent < prevPct {
			t.Fatalf("uploading Percent regressed: %d < %d", ev.Percent, prevPct)
		}
		if ev.BytesDone > 0 && ev.BytesDone < ev.BytesTotal && ev.Percent > 0 && ev.Percent < 100 {
			sawIntermediateUpload = true
		}
		prevBytes = ev.BytesDone
		prevPct = ev.Percent
	}
	if !sawIntermediateUpload {
		t.Fatalf("expected live intermediate uploading byte/percent updates, got %+v", upEvents)
	}
	if prevBytes != int64(videoSize) || prevPct != 100 {
		t.Fatalf("expected uploading to finish at (%d, 100%%), got (%d, %d%%)", videoSize, prevBytes, prevPct)
	}

	// 4. Cleaning assertions: HasPercent=true, Percent=99.
	if len(cleanEvents) != 1 || !cleanEvents[0].HasPercent || cleanEvents[0].Percent != 99 || cleanEvents[0].DirectLocal {
		t.Fatalf("unexpected cleaning progress: %+v", cleanEvents)
	}
}

func TestRunDirectLocalProgressFlagAndCopyFinalFlush(t *testing.T) {
	installHelper7z(t, "HELPER_7Z_EMIT_PROGRESS=1")

	root := t.TempDir()
	inboxDir := filepath.Join(root, "inbox")
	if err := os.MkdirAll(inboxDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	zipPath := filepath.Join(inboxDir, "DirectPack.zip")
	writeZipFile(t, zipPath, map[string][]byte{
		"clip.mp4": bytes.Repeat([]byte("D"), 8192),
	}, "")

	// Also verify copyLocalFileStreaming emits final byte count even on fast small files.
	copyDst := filepath.Join(t.TempDir(), "copied.zip")
	var lastCopied int64
	written, err := copyLocalFileStreaming(context.Background(), zipPath, copyDst, make([]byte, 4096), func(n int64) {
		lastCopied = n
	})
	if err != nil {
		t.Fatalf("copyLocalFileStreaming err = %v", err)
	}
	if lastCopied != written || written == 0 {
		t.Fatalf("copyLocalFileStreaming final onBytes = %d, want %d", lastCopied, written)
	}

	localClient, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	cfg := config.DefaultConfig()
	cfg.Engine.MinVideoMB = 0
	cfg.Engine.ExtractTempDir = filepath.Join(t.TempDir(), "tmp")

	var events []Progress
	_, err = Run(context.Background(), RunRequest{
		Client:       localClient,
		Cfg:          cfg,
		ParentRef:    "/inbox",
		Target:       storage.Entry{ID: "/inbox/DirectPack.zip", Name: "DirectPack.zip"},
		DeleteSource: true,
		OnProgress: func(p Progress) {
			events = append(events, p)
		},
	})
	if err != nil {
		t.Fatalf("Run direct local err = %v", err)
	}

	var sawExtract, sawUpload, sawClean bool
	for _, ev := range events {
		if ev.Phase == "downloading" {
			t.Fatalf("direct local run must skip downloading phase, got %+v", ev)
		}
		if ev.Phase == "extracting" {
			sawExtract = true
			if !ev.DirectLocal || !ev.HasPercent {
				t.Fatalf("expected DirectLocal=true & HasPercent=true in extracting, got %+v", ev)
			}
		}
		if ev.Phase == "uploading" {
			sawUpload = true
			if !ev.DirectLocal || !ev.HasPercent {
				t.Fatalf("expected DirectLocal=true & HasPercent=true in uploading, got %+v", ev)
			}
		}
		if ev.Phase == "cleaning" {
			sawClean = true
			if !ev.DirectLocal || !ev.HasPercent || ev.Percent != 99 {
				t.Fatalf("expected DirectLocal=true & Percent=99 in cleaning, got %+v", ev)
			}
		}
	}
	if !sawExtract || !sawUpload || !sawClean {
		t.Fatalf("missing direct local phases: extract=%v upload=%v clean=%v", sawExtract, sawUpload, sawClean)
	}
}
