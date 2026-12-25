package api

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/archive"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// TestHelperExtract7zProcess acts as a fake `7zz` executable invoked via KURAKEEP_7Z_BIN
// so end-to-end API extract tests run deterministically without a system 7-Zip installation.
func TestHelperExtract7zProcess(t *testing.T) {
	if os.Getenv("GO_WANT_API_HELPER_7Z") != "1" {
		return
	}
	os.Exit(runAPIHelper7z(os.Args))
}

func runAPIHelper7z(osArgs []string) int {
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
		fmt.Println("7-Zip (z) 24.09 (x64) : Fake API Test Binary")
		return 0
	}

	var outDir, archivePath string
	afterDashDash := false
	for _, a := range args[1:] {
		if !afterDashDash && a == "--" {
			afterDashDash = true
			continue
		}
		if !afterDashDash {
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

	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: Can not open the file as archive: %v\n", err)
		return 2
	}
	defer zr.Close()

	switch subcmd {
	case "l":
		fmt.Printf("--\nPath = %s\nType = zip\n\n----------\n", archivePath)
		for _, f := range zr.File {
			fmt.Printf("Path = %s\nSize = %d\nAttributes = A\n\n", f.Name, f.UncompressedSize64)
		}
		return 0

	case "x":
		for _, f := range zr.File {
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
		return 0

	default:
		fmt.Fprintf(os.Stderr, "ERROR: unsupported subcommand %s\n", subcmd)
		return 2
	}
}

func installFake7zBin(t *testing.T) string {
	t.Helper()
	binDir := t.TempDir()
	testBin, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatalf("filepath.Abs(os.Args[0]): %v", err)
	}

	var wrapperPath string
	if runtime.GOOS == "windows" {
		wrapperPath = filepath.Join(binDir, "fake7zz.cmd")
		script := fmt.Sprintf(
			"@echo off\r\nset GO_WANT_API_HELPER_7Z=1\r\n\"%s\" -test.run=TestHelperExtract7zProcess -- %%*\r\n",
			testBin,
		)
		if err := os.WriteFile(wrapperPath, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake7zz.cmd: %v", err)
		}
	} else {
		wrapperPath = filepath.Join(binDir, "fake7zz.sh")
		script := fmt.Sprintf(
			"#!/bin/sh\nexport GO_WANT_API_HELPER_7Z=1\nexec %q -test.run=TestHelperExtract7zProcess -- \"$@\"\n",
			testBin,
		)
		if err := os.WriteFile(wrapperPath, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake7zz.sh: %v", err)
		}
	}

	t.Setenv("KURAKEEP_7Z_BIN", wrapperPath)
	return wrapperPath
}

func createTestZipFile(t *testing.T, zipPath string, files map[string][]byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(zipPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatalf("os.Create(%s): %v", zipPath, err)
	}
	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			t.Fatalf("zip.Create(%s): %v", name, err)
		}
		if _, err := w.Write(content); err != nil {
			_ = zw.Close()
			_ = f.Close()
			t.Fatalf("zip.Write(%s): %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		t.Fatalf("zip.Close: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("file.Close: %v", err)
	}
}

func TestExtractCapabilitiesEndpoint(t *testing.T) {
	fakeBin := installFake7zBin(t)
	env := setupExplorerTestEnv(t, newAPIMockExplorerStorage(config.BackendCD2))

	// Unauthenticated request must be rejected.
	if resp, _ := env.doJSON(t, http.MethodGet, "/api/explorer/extract/capabilities", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated capabilities status = %d, want 401", resp.StatusCode)
	}

	env.login(t, "secret")

	customTemp := filepath.Join(t.TempDir(), "custom-extract-tmp")
	cfg := config.DefaultConfig()
	cfg.Engine.ExtractTempDir = customTemp
	cfg.Engine.ExtractPasswords = []string{"pass1", "pass2", "pass1"}
	cfg.Engine.ExtractMaxNestedDepth = 3
	if err := env.db.SaveConfig(t.Context(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	resp, body := env.doJSON(t, http.MethodGet, "/api/explorer/extract/capabilities", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/explorer/extract/capabilities status = %d, body = %s", resp.StatusCode, string(body))
	}

	var caps struct {
		Available      bool   `json:"available"`
		Binary         string `json:"binary"`
		Version        string `json:"version"`
		TempDir        string `json:"temp_dir"`
		FreeBytes      uint64 `json:"free_bytes"`
		PasswordsCount int    `json:"passwords_count"`
		MaxNestedDepth int    `json:"max_nested_depth"`
		Error          string `json:"error"`
	}
	if err := json.Unmarshal(body, &caps); err != nil {
		t.Fatalf("unmarshal capabilities: %v (body=%s)", err, string(body))
	}
	if !caps.Available {
		t.Fatalf("capabilities.available = false (error=%q), want true", caps.Error)
	}
	if caps.Binary != fakeBin {
		t.Fatalf("capabilities.binary = %q, want %q", caps.Binary, fakeBin)
	}
	if caps.TempDir != customTemp {
		t.Fatalf("capabilities.temp_dir = %q, want %q", caps.TempDir, customTemp)
	}
	if caps.FreeBytes == 0 {
		t.Fatalf("capabilities.free_bytes = 0, want > 0")
	}
	if caps.PasswordsCount != 2 {
		t.Fatalf("capabilities.passwords_count = %d, want 2 (deduplicated)", caps.PasswordsCount)
	}
	if caps.MaxNestedDepth != 3 {
		t.Fatalf("capabilities.max_nested_depth = %d, want 3", caps.MaxNestedDepth)
	}
}

func TestExplorerListClassifiesArchiveKind(t *testing.T) {
	mock := newAPIMockExplorerStorage(config.BackendCD2)
	mock.subFilesByDir["/115/inbox"] = []storage.CloudFileInfo{
		{ID: "/115/inbox/movie.zip", Name: "movie.zip", FullPath: "/115/inbox/movie.zip", Size: 1024},
		{ID: "/115/inbox/pack.part1.rar", Name: "pack.part1.rar", FullPath: "/115/inbox/pack.part1.rar", Size: 2048},
		{ID: "/115/inbox/split.7z.001", Name: "split.7z.001", FullPath: "/115/inbox/split.7z.001", Size: 4096},
		{ID: "/115/inbox/[98T.la] SSIS-001.zip", Name: "[98T.la] SSIS-001.zip", FullPath: "/115/inbox/[98T.la] SSIS-001.zip", Size: 8192},
		{ID: "/115/inbox/readme.txt", Name: "readme.txt", FullPath: "/115/inbox/readme.txt", Size: 100},
	}

	env := setupExplorerTestEnv(t, mock)
	env.login(t, "secret")

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "token"
	cfg.Words.AdWords = append(cfg.Words.AdWords, "98t.la")
	if err := env.db.SaveConfig(t.Context(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	resp, body := env.doJSON(t, http.MethodGet, "/api/explorer/list?ref=/115/inbox", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/explorer/list status = %d, body = %s", resp.StatusCode, string(body))
	}

	var listResp struct {
		Items []explorerItem `json:"items"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil {
		t.Fatalf("unmarshal explorer list: %v", err)
	}

	byName := make(map[string]explorerItem, len(listResp.Items))
	for _, it := range listResp.Items {
		byName[it.Name] = it
	}

	for _, name := range []string{"movie.zip", "pack.part1.rar", "split.7z.001", "[98T.la] SSIS-001.zip"} {
		it, ok := byName[name]
		if !ok {
			t.Fatalf("missing item %q in explorer list", name)
		}
		if it.Kind != "archive" {
			t.Errorf("%s kind = %q, want \"archive\"", name, it.Kind)
		}
		if it.IsJunk {
			t.Errorf("%s is_junk = true, want false", name)
		}
	}

	if txt, ok := byName["readme.txt"]; !ok || txt.Kind != "junk" || !txt.IsJunk {
		t.Fatalf("readme.txt = %+v, want kind=junk and is_junk=true", txt)
	}
}

func TestExplorerExtractInspectGroupsVolumes(t *testing.T) {
	mock := newAPIMockExplorerStorage(config.BackendCD2)
	mock.subFilesByDir["/115/inbox"] = []storage.CloudFileInfo{
		{ID: "/115/inbox/SSIS-001.part2.rar", Name: "SSIS-001.part2.rar", FullPath: "/115/inbox/SSIS-001.part2.rar", Size: 2000},
		{ID: "/115/inbox/SSIS-001.part1.rar", Name: "SSIS-001.part1.rar", FullPath: "/115/inbox/SSIS-001.part1.rar", Size: 3000},
		{ID: "/115/inbox/SSIS-001.part3.rar", Name: "SSIS-001.part3.rar", FullPath: "/115/inbox/SSIS-001.part3.rar", Size: 1000},
		{ID: "/115/inbox/unrelated.zip", Name: "unrelated.zip", FullPath: "/115/inbox/unrelated.zip", Size: 9999},
	}

	env := setupExplorerTestEnv(t, mock)
	env.login(t, "secret")

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "token"
	if err := env.db.SaveConfig(t.Context(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	resp, body := env.doJSON(t, http.MethodPost, "/api/explorer/extract/inspect", map[string]any{
		"parent_ref": "/115/inbox",
		"item_id":    "/115/inbox/SSIS-001.part2.rar",
		"item_name":  "SSIS-001.part2.rar",
		"is_dir":     false,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/explorer/extract/inspect status = %d, body = %s", resp.StatusCode, string(body))
	}

	var got extractInspectResponse
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal inspect response: %v (body=%s)", err, string(body))
	}
	if got.EntryName != "SSIS-001.part1.rar" {
		t.Errorf("entry_name = %q, want \"SSIS-001.part1.rar\"", got.EntryName)
	}
	if len(got.Volumes) != 3 {
		t.Fatalf("len(volumes) = %d, want 3: %+v", len(got.Volumes), got.Volumes)
	}
	wantNames := []string{"SSIS-001.part1.rar", "SSIS-001.part2.rar", "SSIS-001.part3.rar"}
	for i, want := range wantNames {
		if got.Volumes[i].Name != want {
			t.Errorf("volumes[%d].name = %q, want %q", i, got.Volumes[i].Name, want)
		}
	}
	const wantTotal int64 = 6000
	if got.TotalBytes != wantTotal {
		t.Errorf("total_bytes = %d, want %d", got.TotalBytes, wantTotal)
	}
	const wantEst uint64 = 6000 * 21 / 10
	if got.EstimatedTempBytes != wantEst {
		t.Errorf("estimated_temp_bytes = %d, want %d", got.EstimatedTempBytes, wantEst)
	}
	if got.FreeBytes == 0 {
		t.Errorf("free_bytes = 0, want > 0")
	}
	if got.DefaultDestDir != "/115/inbox/SSIS-001" {
		t.Errorf("default_dest_dir = %q, want \"/115/inbox/SSIS-001\"", got.DefaultDestDir)
	}
	if !got.IsKnownArchive {
		t.Errorf("is_known_archive = false, want true")
	}
	if got.IsLocalDirect {
		t.Errorf("is_local_direct = true, want false for remote CD2 without local mount")
	}
}

func TestExplorerExtractStartAsyncLifecycle(t *testing.T) {
	installFake7zBin(t)

	localRoot := t.TempDir()
	inboxDir := filepath.Join(localRoot, "inbox")
	zipPath := filepath.Join(inboxDir, "SSIS-999.zip")
	videoPayload := []byte("fake-video-binary-content-0123456789")
	createTestZipFile(t, zipPath, map[string][]byte{
		"SSIS-999.mp4": videoPayload,
		"ad.txt":       []byte("spam advertisement"),
	})

	localClient, err := storage.NewLocalClient(localRoot)
	if err != nil {
		t.Fatalf("NewLocalClient error = %v", err)
	}

	env := setupExplorerTestEnv(t, localClient)
	env.login(t, "secret")

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = localRoot
	cfg.Engine.MinVideoMB = 0
	cfg.Engine.ExtractTempDir = filepath.Join(t.TempDir(), "extract-tmp")
	if err := env.db.SaveConfig(t.Context(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	// Verify inspect detects local direct read on LocalClient.
	inspResp, inspBody := env.doJSON(t, http.MethodPost, "/api/explorer/extract/inspect", map[string]any{
		"parent_ref": "/inbox",
		"item_id":    "/inbox/SSIS-999.zip",
		"item_name":  "SSIS-999.zip",
		"is_dir":     false,
	})
	if inspResp.StatusCode != http.StatusOK {
		t.Fatalf("inspect local status = %d, body = %s", inspResp.StatusCode, string(inspBody))
	}
	var insp extractInspectResponse
	if err := json.Unmarshal(inspBody, &insp); err != nil {
		t.Fatalf("unmarshal local inspect: %v", err)
	}
	if !insp.IsLocalDirect {
		t.Fatalf("local inspect is_local_direct = false, want true")
	}
	if insp.DefaultDestDir != "/inbox/SSIS-999" {
		t.Fatalf("local inspect default_dest_dir = %q, want \"/inbox/SSIS-999\"", insp.DefaultDestDir)
	}

	onlyMedia := true
	extractNested := false
	startResp, startBody := env.doJSON(t, http.MethodPost, "/api/explorer/extract/start", map[string]any{
		"parent_ref":     "/inbox",
		"item_id":        "/inbox/SSIS-999.zip",
		"item_name":      "SSIS-999.zip",
		"is_dir":         false,
		"dest_dir":       "/inbox/SSIS-999",
		"only_media":     onlyMedia,
		"extract_nested": extractNested,
		"delete_source":  false,
	})
	if startResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /api/explorer/extract/start status = %d, want 202, body = %s", startResp.StatusCode, string(startBody))
	}

	var initSnap engine.BgTaskSnapshot
	if err := json.Unmarshal(startBody, &initSnap); err != nil {
		t.Fatalf("unmarshal start snapshot: %v", err)
	}
	if initSnap.Kind != engine.BgKindArchiveExtract {
		t.Fatalf("initial snapshot kind = %q, want %q", initSnap.Kind, engine.BgKindArchiveExtract)
	}

	// Poll GET /api/tasks/bg?kind=archive_extract until finished.
	var finalSnap engine.BgTaskSnapshot
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		bgResp, bgBody := env.doJSON(t, http.MethodGet, "/api/tasks/bg?kind="+engine.BgKindArchiveExtract, nil)
		if bgResp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/tasks/bg status = %d, body = %s", bgResp.StatusCode, string(bgBody))
		}
		if err := json.Unmarshal(bgBody, &finalSnap); err != nil {
			t.Fatalf("unmarshal bg task snapshot: %v", err)
		}
		if !finalSnap.Running && finalSnap.Status != engine.BgTaskRunning {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	if finalSnap.Status != engine.BgTaskDone {
		t.Fatalf("final task status = %q (message=%q, errors=%v), want %q", finalSnap.Status, finalSnap.Message, finalSnap.Errors, engine.BgTaskDone)
	}
	if finalSnap.Succeeded != 1 || finalSnap.Failed != 0 {
		t.Fatalf("final counts succeeded=%d failed=%d, want 1/0", finalSnap.Succeeded, finalSnap.Failed)
	}

	// Verify video file was extracted into destination directory and spam txt was filtered out.
	extractedVideo := filepath.Join(localRoot, "inbox", "SSIS-999", "SSIS-999.mp4")
	gotBytes, err := os.ReadFile(extractedVideo)
	if err != nil {
		t.Fatalf("expected extracted video %s: %v", extractedVideo, err)
	}
	if string(gotBytes) != string(videoPayload) {
		t.Fatalf("extracted video content mismatch: got %q, want %q", string(gotBytes), string(videoPayload))
	}
	filteredAd := filepath.Join(localRoot, "inbox", "SSIS-999", "ad.txt")
	if _, err := os.Stat(filteredAd); !os.IsNotExist(err) {
		t.Fatalf("expected ad.txt to be filtered out when only_media=true, stat err = %v", err)
	}
	if finalSnap.Total != 100 || finalSnap.Done != 100 {
		t.Fatalf("expected final progress 100/100, got %d/%d", finalSnap.Done, finalSnap.Total)
	}
}

func TestExtractProgressTrackerAndTempDirGuard(t *testing.T) {
	tr := newExtractProgressTracker()
	t0 := time.Unix(1735200000, 0)

	// 1. Download phase: 0 -> 60 MB in 2s = 30 MB/s, remaining 240 MB -> ETA = 8s.
	const mb int64 = 1024 * 1024
	m0 := tr.Observe(t0, archive.Progress{
		Phase: "downloading", BytesDone: 0, BytesTotal: 300 * mb, Percent: 0, HasPercent: true,
	})
	if m0.PhasePercent != 0 || m0.SpeedBps != 0 || m0.EtaSec != -1 {
		t.Fatalf("unexpected initial download metrics: %+v", m0)
	}

	m1 := tr.Observe(t0.Add(2*time.Second), archive.Progress{
		Phase: "downloading", BytesDone: 60 * mb, BytesTotal: 300 * mb, Percent: 20, HasPercent: true,
	})
	if m1.PhasePercent != 20 {
		t.Fatalf("download phase_percent = %d, want 20", m1.PhasePercent)
	}
	if m1.SpeedBps != 30*mb {
		t.Fatalf("download speed_bps = %d, want %d", m1.SpeedBps, 30*mb)
	}
	if m1.EtaSec != 8 {
		t.Fatalf("download eta_sec = %d, want 8", m1.EtaSec)
	}

	// 2. Extracting phase resets speed and computes ETA from percentage elapsed time.
	m2 := tr.Observe(t0.Add(3*time.Second), archive.Progress{
		Phase: "extracting", Percent: 0, HasPercent: true, DirectLocal: true,
	})
	if m2.PhasePercent != 0 || m2.SpeedBps != 0 || m2.EtaSec != -1 {
		t.Fatalf("unexpected initial extract metrics: %+v", m2)
	}
	m3 := tr.Observe(t0.Add(13*time.Second), archive.Progress{
		Phase: "extracting", Percent: 50, HasPercent: true, DirectLocal: true,
	})
	if m3.PhasePercent != 50 || m3.SpeedBps != 0 || m3.EtaSec != 10 {
		t.Fatalf("unexpected 50%% extract metrics: %+v", m3)
	}

	// 3. validateExtractTempDirWritable rejects paths inside Cover.LocalMountPrefix.
	mountDir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Cover.LocalMountPrefix = mountDir
	if err := validateExtractTempDirWritable(cfg, filepath.Join(mountDir, "download")); err == nil {
		t.Fatal("expected validateExtractTempDirWritable to reject temp dir inside LocalMountPrefix")
	}
	okTemp := filepath.Join(t.TempDir(), "extract_tmp")
	if err := validateExtractTempDirWritable(cfg, okTemp); err != nil {
		t.Fatalf("expected writable local temp dir to succeed, got %v", err)
	}
}
