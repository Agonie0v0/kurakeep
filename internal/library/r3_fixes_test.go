package library

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/netguard"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestR3StrmSSRFBlockingInResolveStreamProbeAndFFmpeg(t *testing.T) {
	origLookup := netguard.LookupNetIP
	t.Cleanup(func() { netguard.LookupNetIP = origLookup })
	netguard.LookupNetIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "169.254.169.254.nip.io":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "aliyun-meta.evil.test":
			return []netip.Addr{netip.MustParseAddr("100.100.100.200")}, nil
		case "aws6-meta.evil.test":
			return []netip.Addr{netip.MustParseAddr("fd00:ec2::254")}, nil
		case "lan.local.test":
			return []netip.Addr{netip.MustParseAddr("192.168.1.50")}, nil
		default:
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
	}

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

	mkStrm := func(num, content string) {
		dir := filepath.Join(libRoot, num)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, num+".strm"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	blockedCases := map[string]string{
		"SSRF-001": "http://169.254.169.254/latest/meta-data/iam/security-credentials/\n",
		"SSRF-002": "http://100.100.100.200/latest/meta-data/\n",
		"SSRF-003": "http://[fd00:ec2::254]/latest/meta-data/\n",
		"SSRF-004": "http://2852039166/latest/meta-data/\n",
		"SSRF-005": "http://0251.0376.0251.0376/latest/meta-data/\n",
		"SSRF-006": "http://0xa9fea9fe/latest/meta-data/\n",
		"SSRF-007": "http://metadata.google.internal/computeMetadata/v1/\n",
		"SSRF-008": "http://169.254.169.254.nip.io/latest/meta-data/\n",
		"SSRF-009": "http://aliyun-meta.evil.test/video.mp4\n",
		"SSRF-010": "https://aws6-meta.evil.test/video.mp4\n",
		"SSRF-011": "http://0.0.0.0/video.mp4\n",
	}
	for num, content := range blockedCases {
		mkStrm(num, content)
	}
	mkStrm("SAFE-001", "http://192.168.1.50:8096/video.mp4\n")
	mkStrm("SAFE-002", "http://lan.local.test:8080/movie.mkv\n")

	var probeCalls atomic.Int32
	svc := New(d, covSvc, nil, Options{
		DataDir:    dataDir,
		LoadConfig: d.LoadConfig,
		Prober: fakeProber{fn: func(src *storage.DownloadSource) (*cover.MediaProbeInfo, error) {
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
	if err != nil {
		t.Fatal(err)
	}
	byNum := map[string]int64{}
	for _, it := range items {
		byNum[it.Number] = it.ID
	}

	for num, raw := range blockedCases {
		targetURL := strings.TrimSpace(raw)
		if _, err := svc.ResolveStream(ctx, byNum[num], "feature", false); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("ResolveStream(%s, direct) = %v, want ErrInvalidArgument", num, err)
		}
		if _, err := svc.ResolveStream(ctx, byNum[num], "feature", true); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("ResolveStream(%s, transcode) = %v, want ErrInvalidArgument", num, err)
		}
		if _, err := svc.ProbeItem(ctx, byNum[num]); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("ProbeItem(%s) = %v, want ErrInvalidArgument", num, err)
		}
		if _, err := BuildFFmpegPipeArgs(&storage.DownloadSource{URL: targetURL}, true, 0); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("BuildFFmpegPipeArgs(%s) = %v, want ErrInvalidArgument", targetURL, err)
		}
	}
	if probeCalls.Load() != 0 {
		t.Fatalf("Prober must NEVER be invoked for SSRF .strm targets, got %d calls", probeCalls.Load())
	}

	// Safe LAN/local URLs remain allowed.
	for _, num := range []string{"SAFE-001", "SAFE-002"} {
		st, err := svc.ResolveStream(ctx, byNum[num], "feature", true)
		if err != nil {
			t.Fatalf("ResolveStream(%s) err = %v", num, err)
		}
		if st.FileID == "" {
			t.Fatalf("ResolveStream(%s) missing FileID", num)
		}
		pr, err := svc.ProbeItem(ctx, byNum[num])
		if err != nil || !pr.Probed {
			t.Fatalf("ProbeItem(%s) = (%+v, %v)", num, pr, err)
		}
	}
}

func TestR3StrmWindowsUNCBlockedBeforeEvalSymlinksAndSMB(t *testing.T) {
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

	uncCases := map[string]string{
		"UNC-001": `\\198.51.100.1\share\leak.mp4` + "\n",
		"UNC-002": `//198.51.100.1/share/leak.mp4` + "\n",
		"UNC-003": `\\?\UNC\198.51.100.1\share\leak.mp4` + "\n",
		"UNC-004": `\\.\pipe\ntlm_probe` + "\n",
	}
	for num, content := range uncCases {
		dir := filepath.Join(libRoot, num)
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, num+".strm"), []byte(content), 0o644)
	}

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
	if err != nil {
		t.Fatal(err)
	}
	byNum := map[string]int64{}
	for _, it := range items {
		byNum[it.Number] = it.ID
	}

	start := time.Now()
	for num := range uncCases {
		if _, err := svc.ResolveStream(ctx, byNum[num], "feature", false); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("ResolveStream(%s) = %v, want ErrInvalidArgument", num, err)
		}
		if _, err := svc.ProbeItem(ctx, byNum[num]); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("ProbeItem(%s) = %v, want ErrInvalidArgument", num, err)
		}
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("UNC rejection took %v, likely triggered outbound SMB!", elapsed)
	}
	if probeCalls.Load() != 0 {
		t.Fatalf("Prober must NEVER be invoked for untrusted UNC .strm targets, got %d calls", probeCalls.Load())
	}

	// Unit-test UNC root prefix matcher directly.
	trusted := []string{`\\nas.local\media\movies`}
	if !matchesTrustedUNCRoot(trusted, `\\NAS.LOCAL\MEDIA\movies\clip.mp4`) {
		t.Fatal("same-origin UNC file under trusted UNC root must match")
	}
	if !matchesTrustedUNCRoot(trusted, `//nas.local/media/movies/sub/clip.mp4`) {
		t.Fatal("forward-slash same-origin UNC file under trusted UNC root must match")
	}
	if matchesTrustedUNCRoot(trusted, `\\nas.local\media\other\clip.mp4`) {
		t.Fatal("sibling folder outside trusted UNC subfolder must NOT match")
	}
	if matchesTrustedUNCRoot(trusted, `\\nas.local\other\movies\clip.mp4`) {
		t.Fatal("different share on same server must NOT match")
	}
	if matchesTrustedUNCRoot(trusted, `\\evil.local\media\movies\clip.mp4`) {
		t.Fatal("different server must NOT match")
	}
	if matchesTrustedUNCRoot(trusted, `\\nas.local\media\movies\..\..\..\other\clip.mp4`) {
		t.Fatal("traversal above UNC share must NOT match")
	}
}

type fakeCloudStrmClient struct {
	backend string
	entries map[string][]storage.Entry
	files   map[string][]byte
}

func (f *fakeCloudStrmClient) BackendName() string                 { return f.backend }
func (f *fakeCloudStrmClient) StorageInstanceID() string           { return "115:test-account" }
func (f *fakeCloudStrmClient) TestConnection(context.Context) error { return nil }
func (f *fakeCloudStrmClient) ResolveDir(_ context.Context, ref string) (string, error) {
	return ref, nil
}
func (f *fakeCloudStrmClient) ListDir(_ context.Context, dirID string) ([]storage.Entry, error) {
	return f.entries[dirID], nil
}
func (f *fakeCloudStrmClient) Mkdir(context.Context, string, string, *storage.Pacer) (string, error) {
	return "", nil
}
func (f *fakeCloudStrmClient) Rename(context.Context, string, string, *storage.Pacer) error {
	return nil
}
func (f *fakeCloudStrmClient) Move(context.Context, string, string, *storage.Pacer) error {
	return nil
}
func (f *fakeCloudStrmClient) Delete(context.Context, []string, *storage.Pacer, string) error {
	return nil
}
func (f *fakeCloudStrmClient) GetDownloadSource(_ context.Context, fileID string, _ storage.DownloadOptions) (*storage.DownloadSource, error) {
	return &storage.DownloadSource{URL: "https://cdn.example.com/raw/" + fileID}, nil
}
func (f *fakeCloudStrmClient) DownloadBytes(_ context.Context, fileID string, _ int64, _ storage.DownloadOptions) ([]byte, error) {
	b, ok := f.files[fileID]
	if !ok {
		return nil, os.ErrNotExist
	}
	return b, nil
}

func TestR3PureRemoteCloudStrmCannotReadLocalRootAndStreamSourceFileID(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, localRoot := setupTestEnv(t)
	mountRoot := t.TempDir()

	// Create a sensitive file inside host LocalRoot and a mounted file inside LocalMountPrefix.
	localSecret := filepath.Join(localRoot, "private-local.mp4")
	_ = os.WriteFile(localSecret, []byte("host-local-secret"), 0o644)
	mountMedia := filepath.Join(mountRoot, "cloud", "CLOUD-001.mp4")
	_ = os.MkdirAll(filepath.Dir(mountMedia), 0o755)
	_ = os.WriteFile(mountMedia, []byte("mounted-cloud-video"), 0o644)
	realMountMedia, _ := filepath.EvalSymlinks(mountMedia)
	if realMountMedia == "" {
		realMountMedia = mountMedia
	}
	realMountMedia, _ = filepath.Abs(realMountMedia)

	cfg, err := d.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend = config.Backend115
	cfg.LocalRoot = localRoot
	cfg.Cover.LocalMountPrefix = "" // first test with NO LocalMountPrefix
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	cloud := &fakeCloudStrmClient{
		backend: config.Backend115,
		entries: map[string][]storage.Entry{
			"root-1": {
				{ID: "dir-local-leak", Name: "CLOUD-901", IsDir: true},
				{ID: "dir-mount-ok", Name: "CLOUD-902", IsDir: true},
				{ID: "dir-trailer", Name: "CLOUD-903", IsDir: true},
			},
			"dir-local-leak": {
				{ID: "fid-leak", Name: "CLOUD-901.strm", Size: 64},
			},
			"dir-mount-ok": {
				{ID: "fid-mount", Name: "CLOUD-902.strm", Size: 64},
			},
			"dir-trailer": {
				{ID: "fid-main", Name: "CLOUD-903.mp4", Size: 2048},
				{ID: "fid-trailer-fallback", Name: "CLOUD-903-trailer.mp4", Size: 512},
			},
		},
		files: map[string][]byte{
			"fid-leak":  []byte(localSecret + "\n"),
			"fid-mount": []byte(mountMedia + "\n"),
		},
	}

	svc := New(d, covSvc, func(config.AppConfig) (storage.Client, error) {
		return cloud, nil
	}, Options{
		DataDir:    dataDir,
		LoadConfig: d.LoadConfig,
	})

	root, err := svc.AddRoot(ctx, RootInput{Name: "115Cloud", CategoryID: "jav", Backend: config.Backend115, RootPath: "root-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	items, _, err := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if err != nil {
		t.Fatal(err)
	}
	byNum := map[string]int64{}
	for _, it := range items {
		byNum[it.Number] = it.ID
	}

	// 1. Without LocalMountPrefix, pure remote cloud .strm pointing to host LocalRoot MUST be rejected!
	if _, err := svc.ResolveStream(ctx, byNum["CLOUD-901"], "feature", false); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("pure remote .strm reading LocalRoot expected ErrInvalidArgument, got %v", err)
	}

	// 2. With LocalMountPrefix configured, pure remote .strm STILL cannot read LocalRoot,
	//    but CAN resolve path_replace targets inside explicit LocalMountPrefix.
	cfg.Cover.LocalMountPrefix = mountRoot
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ResolveStream(ctx, byNum["CLOUD-901"], "feature", false); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("pure remote .strm reading LocalRoot with LocalMountPrefix set expected ErrInvalidArgument, got %v", err)
	}
	stMount, err := svc.ResolveStream(ctx, byNum["CLOUD-902"], "feature", false)
	if err != nil {
		t.Fatalf("pure remote .strm inside LocalMountPrefix err = %v", err)
	}
	if stMount.DownloadSource.LocalPath != realMountMedia || stMount.FileID != "fid-mount" {
		t.Fatalf("unexpected stMount: %+v src=%+v", stMount, stMount.DownloadSource)
	}

	// 3. StreamSource.FileID is populated on trailer directory-fallback branch as well.
	//    Mark any pre-recorded trailer asset row missing so ResolveStream takes the ListDir fallback branch.
	trailerItemID := byNum["CLOUD-903"]
	stFeature, err := svc.ResolveStream(ctx, trailerItemID, "feature", false)
	if err != nil || stFeature.FileID != "fid-main" {
		t.Fatalf("feature ResolveStream = (%+v, %v), want FileID=fid-main", stFeature, err)
	}
	if assets, aerr := d.ListMediaAssets(ctx, trailerItemID); aerr == nil {
		for _, a := range assets {
			if a.Kind == "trailer" {
				a.Status = "missing"
				_ = d.UpsertMediaAsset(ctx, &a)
			}
		}
	}
	stTrailer, err := svc.ResolveStream(ctx, trailerItemID, "trailer", false)
	if err != nil {
		t.Fatalf("trailer fallback ResolveStream err = %v", err)
	}
	if stTrailer.FileID != "fid-trailer-fallback" {
		t.Fatalf("trailer fallback StreamSource.FileID = %q, want fid-trailer-fallback", stTrailer.FileID)
	}
}
