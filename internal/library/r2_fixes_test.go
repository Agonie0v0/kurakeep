package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestR2ScanSkipsSHA256UnderLocalMountPrefix(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, mountRoot := setupTestEnv(t)

	// Place library root inside cfg.Cover.LocalMountPrefix; scan MUST skip full-file SHA256.
	libDir := filepath.Join(mountRoot, "115", "JAV")
	movieDir := filepath.Join(libDir, "SSIS-601")
	if err := os.MkdirAll(movieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(movieDir, "SSIS-601.mp4"), []byte("mounted-video-content"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := d.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = libDir
	cfg.Cover.LocalMountPrefix = mountRoot
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	svc := New(d, covSvc, nil, Options{DataDir: dataDir, LoadConfig: d.LoadConfig})
	root, err := svc.AddRoot(ctx, RootInput{Name: "MountLib", CategoryID: "jav", Backend: config.BackendLocal, RootPath: libDir})
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.ScanRoot(ctx, root.ID)
	if err != nil || res.CreatedItems != 1 || len(res.Errors) != 0 {
		t.Fatalf("ScanRoot under LocalMountPrefix failed: res=%+v err=%v", res, err)
	}
	items, _, err := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if err != nil || len(items) != 1 {
		t.Fatalf("ListItems = (%+v, %v)", items, err)
	}
	files, err := d.ListMediaFiles(ctx, items[0].ID)
	if err != nil || len(files) != 1 {
		t.Fatalf("ListMediaFiles = (%+v, %v)", files, err)
	}
	if files[0].Fingerprint != "" {
		t.Fatalf("expected empty Fingerprint under LocalMountPrefix, got %q", files[0].Fingerprint)
	}
}

func TestR2StrmLocalPathReplaceCommentsSecurityAndProbeItem(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)
	mountRoot := t.TempDir()
	outsideDir := t.TempDir()

	cfg, err := d.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = libRoot
	cfg.Cover.LocalMountPrefix = mountRoot
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	// Real local media files inside trusted roots (mountRoot and libRoot).
	mountVideo := filepath.Join(mountRoot, "JAV", "STRM-101", "STRM-101.mp4")
	if err := os.MkdirAll(filepath.Dir(mountVideo), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mountVideo, []byte("real-mp4-bytes-on-mount"), 0o644); err != nil {
		t.Fatal(err)
	}
	realMountVideo, err := filepath.EvalSymlinks(mountVideo)
	if err != nil {
		realMountVideo = mountVideo
	}
	realMountVideo, _ = filepath.Abs(realMountVideo)

	relDir := filepath.Join(libRoot, "STRM-102")
	_ = os.MkdirAll(relDir, 0o755)
	relVideo := filepath.Join(relDir, "actual.mkv")
	_ = os.WriteFile(relVideo, []byte("relative-mkv-bytes"), 0o644)
	realRelVideo, _ := filepath.EvalSymlinks(relVideo)
	realRelVideo, _ = filepath.Abs(realRelVideo)

	// Untrusted files: outsideDir and DataDir.
	outsideSecret := filepath.Join(outsideDir, "secret.mp4")
	_ = os.WriteFile(outsideSecret, []byte("secret-outside"), 0o644)
	dataSecret := filepath.Join(dataDir, "kurakeep-secret.db")
	_ = os.WriteFile(dataSecret, []byte("secret-datadir"), 0o644)

	mkStrm := func(num, content string) {
		dir := filepath.Join(libRoot, num)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, num+".strm"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. path_replace local path under LocalMountPrefix with #EXTM3U / #EXTINF comments.
	mkStrm("STRM-101", "#EXTM3U\n#EXTINF:-1,STRM-101\n"+mountVideo+"\n")
	// 2. Relative local path inside libRoot.
	mkStrm("STRM-102", "# comment line\n./actual.mkv\n")
	// 3. Remote HTTP URL with #EXTM3U / #EXTINF comments.
	mkStrm("STRM-103", "\ufeff#EXTM3U\r\n#EXTINF:120,Remote\r\nhttps://stream.example.com/hls/STRM-103.mp4\r\n")
	// 4. Escaping absolute path outside trusted roots.
	mkStrm("STRM-201", outsideSecret+"\n")
	// 5. DataDir path MUST be blocked.
	mkStrm("STRM-202", dataSecret+"\n")
	// 6. Sensitive POSIX system path MUST be blocked.
	mkStrm("STRM-203", "/etc/passwd\n")
	// 7. Relative traversal escaping trusted root.
	mkStrm("STRM-204", "../../../../etc/passwd\n")
	// 8. Comments-only .strm MUST fail.
	mkStrm("STRM-205", "#EXTM3U\n#EXTINF:-1,Empty\n   \n")
	// 9. Symlink inside libRoot pointing to outsideDir (when OS supports symlinks).
	symDir := filepath.Join(libRoot, "STRM-206")
	_ = os.MkdirAll(symDir, 0o755)
	symPath := filepath.Join(symDir, "escape_link.mp4")
	hasSymlink := os.Symlink(outsideSecret, symPath) == nil
	if hasSymlink {
		mkStrm("STRM-206", symPath+"\n")
	}

	var lastProbedSrc *storage.DownloadSource
	var probeCalls atomic.Int32
	svc := New(d, covSvc, nil, Options{
		DataDir:    dataDir,
		LoadConfig: d.LoadConfig,
		Prober: fakeProber{fn: func(src *storage.DownloadSource) (*cover.MediaProbeInfo, error) {
			probeCalls.Add(1)
			cp := *src
			lastProbedSrc = &cp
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

	// Verify STRM-101 (path_replace under LocalMountPrefix with #EXTM3U):
	// ResolveStream (direct + transcode) AND ProbeItem resolve to realMountVideo!
	st101, err := svc.ResolveStream(ctx, byNum["STRM-101"], "feature", false)
	if err != nil {
		t.Fatalf("ResolveStream(STRM-101) err = %v", err)
	}
	if st101.DownloadSource.LocalPath != realMountVideo || st101.DownloadSource.URL != "" || st101.ContentType != "video/mp4" || st101.Size != int64(len("real-mp4-bytes-on-mount")) {
		t.Fatalf("unexpected STRM-101 stream: %+v src=%+v", st101, st101.DownloadSource)
	}
	st101Trans, err := svc.ResolveStream(ctx, byNum["STRM-101"], "feature", true)
	if err != nil {
		t.Fatalf("ResolveStream(STRM-101 transcode) err = %v", err)
	}
	assertFlagPair(t, st101Trans.FFmpegArgs, "-protocol_whitelist", "file,pipe")
	assertFlagPair(t, st101Trans.FFmpegArgs, "-i", realMountVideo)

	pr101, err := svc.ProbeItem(ctx, byNum["STRM-101"])
	if err != nil || !pr101.Probed || pr101.QualityTier != "1080p" {
		t.Fatalf("ProbeItem(STRM-101) = (%+v, %v)", pr101, err)
	}
	if lastProbedSrc == nil || lastProbedSrc.LocalPath != realMountVideo || lastProbedSrc.URL != "" {
		t.Fatalf("ProbeItem(STRM-101) probed wrong source: %+v, want LocalPath=%s", lastProbedSrc, realMountVideo)
	}

	// Verify STRM-102 (relative local path inside libRoot):
	st102, err := svc.ResolveStream(ctx, byNum["STRM-102"], "feature", false)
	if err != nil {
		t.Fatalf("ResolveStream(STRM-102) err = %v", err)
	}
	if st102.DownloadSource.LocalPath != realRelVideo || st102.ContentType != "video/x-matroska" {
		t.Fatalf("unexpected STRM-102 stream: %+v src=%+v", st102, st102.DownloadSource)
	}

	// Verify STRM-103 (remote HTTP URL with #EXTM3U / #EXTINF comments):
	st103, err := svc.ResolveStream(ctx, byNum["STRM-103"], "feature", false)
	if err != nil {
		t.Fatalf("ResolveStream(STRM-103) err = %v", err)
	}
	if st103.DownloadSource.URL != "https://stream.example.com/hls/STRM-103.mp4" || st103.DownloadSource.LocalPath != "" {
		t.Fatalf("unexpected STRM-103 stream: %+v", st103.DownloadSource)
	}
	pr103, err := svc.ProbeItem(ctx, byNum["STRM-103"])
	if err != nil || !pr103.Probed {
		t.Fatalf("ProbeItem(STRM-103) = (%+v, %v)", pr103, err)
	}
	if lastProbedSrc == nil || lastProbedSrc.URL != "https://stream.example.com/hls/STRM-103.mp4" || lastProbedSrc.LocalPath != "" {
		t.Fatalf("ProbeItem(STRM-103) probed wrong source: %+v", lastProbedSrc)
	}

	// Verify ALL unsafe/escaping targets are rejected by BOTH ResolveStream AND ProbeItem without calling Prober!
	probeCallsBefore := probeCalls.Load()
	badNums := []string{"STRM-201", "STRM-202", "STRM-203", "STRM-204", "STRM-205"}
	if hasSymlink {
		badNums = append(badNums, "STRM-206")
	}
	for _, num := range badNums {
		if st, err := svc.ResolveStream(ctx, byNum[num], "feature", false); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("ResolveStream(%s) expected ErrInvalidArgument, got st=%+v err=%v", num, st, err)
		}
		if pr, err := svc.ProbeItem(ctx, byNum[num]); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("ProbeItem(%s) expected ErrInvalidArgument, got pr=%+v err=%v", num, pr, err)
		}
	}
	if probeCalls.Load() != probeCallsBefore {
		t.Fatalf("Prober must NEVER be invoked for invalid/escaping .strm targets: before=%d after=%d", probeCallsBefore, probeCalls.Load())
	}
}
