package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type cnCoverSpyStorage struct {
	*mockStorage
	spyMu           sync.Mutex
	sourcesByID     map[string]*storage.DownloadSource
	errByID         map[string]error
	calls           []string
	invalidateCalls []storage.DirectURLRequest
	delay           time.Duration
	active          atomic.Int32
	maxActive       atomic.Int32
}

func newCNCoverSpyStorage(backend string) *cnCoverSpyStorage {
	return &cnCoverSpyStorage{
		mockStorage: newMockStorage(backend),
		sourcesByID: make(map[string]*storage.DownloadSource),
		errByID:     make(map[string]error),
	}
}

func (s *cnCoverSpyStorage) InvalidateDirectURL(req storage.DirectURLRequest) {
	s.spyMu.Lock()
	s.invalidateCalls = append(s.invalidateCalls, req)
	s.spyMu.Unlock()
}

func (s *cnCoverSpyStorage) getSourceCallsFor(fileID string) int {
	s.spyMu.Lock()
	defer s.spyMu.Unlock()
	n := 0
	for _, id := range s.calls {
		if id == fileID {
			n++
		}
	}
	return n
}

func (s *cnCoverSpyStorage) totalGetSourceCalls() int {
	s.spyMu.Lock()
	defer s.spyMu.Unlock()
	return len(s.calls)
}

func (s *cnCoverSpyStorage) distinctGetSourceFileIDs() int {
	s.spyMu.Lock()
	defer s.spyMu.Unlock()
	seen := make(map[string]struct{}, len(s.calls))
	for _, id := range s.calls {
		seen[id] = struct{}{}
	}
	return len(seen)
}

func (s *cnCoverSpyStorage) totalInvalidateCalls() int {
	s.spyMu.Lock()
	defer s.spyMu.Unlock()
	return len(s.invalidateCalls)
}

func (s *cnCoverSpyStorage) GetDownloadSource(ctx context.Context, fileID string, opts storage.DownloadOptions) (*storage.DownloadSource, error) {
	cur := s.active.Add(1)
	for {
		prev := s.maxActive.Load()
		if cur <= prev || s.maxActive.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer s.active.Add(-1)

	if s.delay > 0 {
		time.Sleep(s.delay)
	}

	s.spyMu.Lock()
	s.calls = append(s.calls, fileID)
	err := s.errByID[fileID]
	if err == nil {
		err = s.errByID[path.Base(fileID)]
	}
	src := s.sourcesByID[fileID]
	if src == nil {
		src = s.sourcesByID[path.Base(fileID)]
	}
	s.spyMu.Unlock()

	if err != nil {
		return nil, err
	}
	if src != nil {
		cp := *src
		return &cp, nil
	}
	return s.mockStorage.GetDownloadSource(ctx, fileID, opts)
}

func makeTestColorJPEG(t *testing.T, w, h int, seed uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x*255/max(1, w) + int(seed)*37) % 256),
				G: uint8((y*255/max(1, h) + int(seed)*73) % 256),
				B: uint8(((x ^ y) + int(seed)*113) % 256),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("jpeg encode: %v", err)
	}
	return buf.Bytes()
}

func makeSyntheticTestMP4(t *testing.T, dir, name, filterExpr string) string {
	t.Helper()
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed in test environment")
	}
	outPath := filepath.Join(dir, name)
	cmd := exec.Command(ffmpegBin,
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", filterExpr,
		"-t", "3",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		outPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg synthetic clip %s skipped: %v (%s)", name, err, string(out))
	}
	return outPath
}

type parsedCNNFO struct {
	XMLName       xml.Name `xml:"movie"`
	Title         string   `xml:"title"`
	OriginalTitle string   `xml:"originaltitle"`
	Premiered     string   `xml:"premiered"`
	Thumb         string   `xml:"thumb"`
	FanartThumb   string   `xml:"fanart>thumb"`
}

func parseCNNFOFile(t *testing.T, filePath string) parsedCNNFO {
	t.Helper()
	raw, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read NFO %s: %v", filePath, err)
	}
	var doc parsedCNNFO
	if err := xml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse NFO %s: %v\n%s", filePath, err, string(raw))
	}
	return doc
}

func TestCNCoverMultiVideoConcurrentCaptureAndPerVideoNFO(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	clipDir := t.TempDir()
	clips := []string{
		makeSyntheticTestMP4(t, clipDir, "c1.mp4", "testsrc=size=640x360:rate=10"),
		makeSyntheticTestMP4(t, clipDir, "c2.mp4", "mandelbrot=size=640x360:rate=10"),
		makeSyntheticTestMP4(t, clipDir, "c3.mp4", "smptebars=size=640x360:rate=10"),
		makeSyntheticTestMP4(t, clipDir, "c4.mp4", "rgbtestsrc=size=640x360:rate=10"),
	}

	database := newTestDB(t)
	spy := newCNCoverSpyStorage(config.Backend115)
	spy.delay = 15 * time.Millisecond
	cnInbox := spy.ensurePath("/downloads/cn")
	cnLib := spy.ensurePath("/media/cn")

	srcDir := spy.addDir(cnInbox, "2024-05-01 多视频合集测试", settled)
	srcNames := []string{"raw_ep1.mp4", "raw_ep2.mp4", "raw_ep3.mp4", "raw_ep4.mp4"}
	targetNames := []string{"01.mp4", "02.mp4", "03.mp4", "04.mp4"}
	moves := make([]fileMovePlan, 0, 4)
	for i := range srcNames {
		id := spy.addFile(srcDir, srcNames[i], 200*1024*1024, settled)
		spy.sourcesByID[id] = &storage.DownloadSource{LocalPath: clips[i], Duration: 3.0}
		moves = append(moves, fileMovePlan{
			Source:     storage.Entry{ID: id, Name: srcNames[i], Size: 200 * 1024 * 1024, Mtime: settled},
			TargetName: targetNames[i],
		})
	}

	strmRoot := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Backend = config.Backend115
	cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
	cfg.CnInbox = "/downloads/cn"
	cfg.CnLibrary = "/media/cn"
	cfg.Engine.DryRun = false
	cfg.Cover = config.CoverConfig{
		Enabled:            true,
		Mode:               config.CoverModeBoth,
		LocalStrmRoot:      strmRoot,
		PreferBundledImage: true,
		CaptureEnabled:     true,
		CapturePercents:    []int{15, 30, 50},
		GenerateFanart:     true,
		GenerateNfo:        true,
		AntiFakeEnabled:    false,
	}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	hub := NewHub()
	evCh, unsub := hub.Subscribe()
	defer unsub()
	var (
		sseMu      sync.Mutex
		sseStatues []SystemStatus
		sseDone    = make(chan struct{})
	)
	go func() {
		defer close(sseDone)
		for ev := range evCh {
			if ev.Type != "status" {
				continue
			}
			var st SystemStatus
			if err := json.Unmarshal(ev.Data, &st); err == nil {
				sseMu.Lock()
				sseStatues = append(sseStatues, st)
				sseMu.Unlock()
			}
		}
	}()

	eng := New(database, hub,
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	eng.coverSvc = cover.NewService(t.TempDir())

	plan := &resourcePlan{
		MediaType:  mediaTypeCN,
		CleanTitle: "多视频合集测试",
		RelDir:     "多视频合集测试",
		TargetDir:  "/media/cn/多视频合集测试",
		Moves:      moves,
	}
	entry := storage.Entry{ID: srcDir, Name: "2024-05-01 多视频合集测试", IsDir: true, Mtime: settled}
	pacer := storage.NewPacer(0, 0, 0, false, nil)

	runRec := &db.RunRecord{StartedAt: now.Unix(), Status: "running", Trigger: "test"}
	if err := database.CreateRun(ctx, runRec); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	runID := runRec.ID

	hist, err := eng.executeIngestWithCover(ctx, cfg, spy, pacer, entry, cnLib, "/downloads/cn/2024-05-01 多视频合集测试", entry.Name, plan, runID, false, "", nil, 0)
	if err != nil {
		t.Fatalf("executeIngestWithCover error = %v", err)
	}

	// 1. GetDownloadSource must have been called sequentially (maxActive == 1) for all 4 videos.
	if got := spy.maxActive.Load(); got != 1 {
		t.Fatalf("GetDownloadSource max concurrency = %d, want 1 (sequential)", got)
	}
	spy.spyMu.Lock()
	callCount := len(spy.calls)
	spy.spyMu.Unlock()
	if callCount != 4 {
		t.Fatalf("GetDownloadSource calls = %d, want 4", callCount)
	}

	// 2. Local STRM directory contains poster.jpg, fanart.jpg, 01..04-poster.jpg, 01..04.nfo, and NO movie.nfo.
	localDir := filepath.Join(strmRoot, "多视频合集测试")
	if _, err := os.Stat(filepath.Join(localDir, "movie.nfo")); !os.IsNotExist(err) {
		t.Fatalf("multi-video folder must not write movie.nfo, stat err = %v", err)
	}
	folderPosterBytes, err := os.ReadFile(filepath.Join(localDir, "poster.jpg"))
	if err != nil || len(folderPosterBytes) == 0 {
		t.Fatalf("missing local folder poster.jpg: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(localDir, "fanart.jpg")); err != nil {
		t.Fatalf("missing local folder fanart.jpg: %v", err)
	}

	perVideoPosters := make([][]byte, 4)
	for i, stem := range []string{"01", "02", "03", "04"} {
		pPath := filepath.Join(localDir, stem+"-poster.jpg")
		pBytes, err := os.ReadFile(pPath)
		if err != nil || len(pBytes) == 0 {
			t.Fatalf("missing local %s-poster.jpg: %v", stem, err)
		}
		img, _, decErr := image.Decode(bytes.NewReader(pBytes))
		if decErr != nil {
			t.Fatalf("invalid JPEG in %s-poster.jpg: %v", stem, decErr)
		}
		if img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
			t.Fatalf("empty image bounds for %s-poster.jpg", stem)
		}
		perVideoPosters[i] = pBytes

		nfoDoc := parseCNNFOFile(t, filepath.Join(localDir, stem+".nfo"))
		wantTitle := "多视频合集测试 " + stem
		if nfoDoc.Title != wantTitle {
			t.Errorf("%s.nfo Title = %q, want %q", stem, nfoDoc.Title, wantTitle)
		}
		if nfoDoc.OriginalTitle != srcNames[i] {
			t.Errorf("%s.nfo OriginalTitle = %q, want %q", stem, nfoDoc.OriginalTitle, srcNames[i])
		}
		if nfoDoc.Thumb != stem+"-poster.jpg" {
			t.Errorf("%s.nfo Thumb = %q, want %q", stem, nfoDoc.Thumb, stem+"-poster.jpg")
		}
		if nfoDoc.FanartThumb != "fanart.jpg" {
			t.Errorf("%s.nfo FanartThumb = %q, want fanart.jpg", stem, nfoDoc.FanartThumb)
		}
		if nfoDoc.Premiered != "2024-05-01" {
			t.Errorf("%s.nfo Premiered = %q, want 2024-05-01", stem, nfoDoc.Premiered)
		}
	}

	// Verify videos actually got distinct frames (not all identical copies of video 0).
	distinctCount := 1
	for i := 1; i < len(perVideoPosters); i++ {
		if !bytes.Equal(perVideoPosters[0], perVideoPosters[i]) {
			distinctCount++
		}
	}
	if distinctCount < 3 {
		t.Fatalf("expected distinct per-video poster frames, only %d differed from video 0", distinctCount)
	}

	// 3. Cloud target directory received poster.jpg, fanart.jpg, 01..04-poster.jpg, and 01..04.nfo, and KeptFiles tracked them.
	cloudNames := testNames(spy.listChildrenByPath("/media/cn/多视频合集测试"))
	for _, want := range []string{
		"poster.jpg", "fanart.jpg",
		"01-poster.jpg", "02-poster.jpg", "03-poster.jpg", "04-poster.jpg",
		"01.nfo", "02.nfo", "03.nfo", "04.nfo",
		"01.mp4", "02.mp4", "03.mp4", "04.mp4",
	} {
		if !slices.Contains(cloudNames, want) {
			t.Errorf("cloud target missing %s: got %v", want, cloudNames)
		}
		if !slices.Contains(hist.KeptFiles, want) {
			t.Errorf("hist.KeptFiles missing %s: got %v", want, hist.KeptFiles)
		}
	}

	// 4. WebUI cover cache saved folder poster.jpg, and video 0 ffprobe metadata was merged into hist.QualityJSON.
	if hist.CoverFile == "" || hist.CoverSource != "ffmpeg" {
		t.Fatalf("unexpected hist cover cache fields: file=%q source=%q", hist.CoverFile, hist.CoverSource)
	}
	cached, err := eng.GetHistoryCoverBytes(ctx, hist.ID)
	if err != nil || !bytes.Equal(cached, folderPosterBytes) {
		t.Fatalf("GetHistoryCoverBytes mismatch: err=%v len=%d", err, len(cached))
	}
	var q cleaner.QualityInfo
	if err := json.Unmarshal([]byte(hist.QualityJSON), &q); err != nil || q.Width != 640 || q.Height != 360 {
		t.Fatalf("expected video 0 ffprobe quality 640x360 in hist.QualityJSON, got %q (err=%v)", hist.QualityJSON, err)
	}

	// 5. Verify start log and per-video (done/total) progress logs were emitted.
	logs, err := database.QueryLogsForRun(ctx, 200, "", "", runID)
	if err != nil {
		t.Fatalf("QueryLogs: %v", err)
	}
	var sawStart, sawProgress4of4 bool
	for _, lg := range logs {
		if strings.Contains(lg.Message, "开始为 多视频合集测试 抽取 4 个视频封面") {
			sawStart = true
		}
		if strings.Contains(lg.Message, "(4/4)") {
			sawProgress4of4 = true
		}
	}
	if !sawStart {
		t.Errorf("expected start log '开始为 多视频合集测试 抽取 4 个视频封面'")
	}
	if !sawProgress4of4 {
		t.Errorf("expected per-video progress log containing (4/4)")
	}

	// 6. Verify SSE step progress updates emitted for cover extraction, poster write, and NFO write.
	unsub()
	<-sseDone
	sseMu.Lock()
	statuses := slices.Clone(sseStatues)
	sseMu.Unlock()
	var sawStepStart, sawStepExtract4, sawStepWriteCover, sawStepWriteNFO bool
	for _, st := range statuses {
		if st.Phase != "cover" {
			continue
		}
		if strings.Contains(st.Detail, "正在抽取封面 (4 个视频)") && st.StepCurrent == 0 && st.StepTotal == 4 {
			sawStepStart = true
		}
		if strings.Contains(st.Detail, "已提取封面 (4/4)") && st.StepCurrent == 4 && st.StepTotal == 4 {
			sawStepExtract4 = true
		}
		if strings.Contains(st.Detail, "正在写入封面文件") {
			sawStepWriteCover = true
		}
		if strings.Contains(st.Detail, "正在写入 NFO 文件") {
			sawStepWriteNFO = true
		}
	}
	if !sawStepStart || !sawStepExtract4 || !sawStepWriteCover || !sawStepWriteNFO {
		t.Errorf("missing expected cover SSE step progress (start=%v extract4=%v writeCover=%v writeNFO=%v), statuses=%+v",
			sawStepStart, sawStepExtract4, sawStepWriteCover, sawStepWriteNFO, statuses)
	}
}

func TestCNCoverMultiVideoFallbackOnSingleVideoFailureAndCaptureDisabled(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	t.Run("single_video_capture_failure_falls_back_to_folder_poster", func(t *testing.T) {
		clipDir := t.TempDir()
		clip1 := makeSyntheticTestMP4(t, clipDir, "c1.mp4", "testsrc=size=640x360:rate=10")
		clip3 := makeSyntheticTestMP4(t, clipDir, "c3.mp4", "mandelbrot=size=640x360:rate=10")
		corruptPath := filepath.Join(clipDir, "corrupt.mp4")
		if err := os.WriteFile(corruptPath, []byte("not-a-video"), 0o644); err != nil {
			t.Fatal(err)
		}

		database := newTestDB(t)
		spy := newCNCoverSpyStorage(config.Backend115)
		cnInbox := spy.ensurePath("/downloads/cn")
		cnLib := spy.ensurePath("/media/cn")

		srcDir := spy.addDir(cnInbox, "部分失败回退测试", settled)
		id1 := spy.addFile(srcDir, "v1.mp4", 100*1024*1024, settled)
		id2 := spy.addFile(srcDir, "v2.mp4", 100*1024*1024, settled)
		id3 := spy.addFile(srcDir, "v3.mp4", 100*1024*1024, settled)
		spy.sourcesByID[id1] = &storage.DownloadSource{LocalPath: clip1, Duration: 3.0}
		spy.sourcesByID[id2] = &storage.DownloadSource{LocalPath: corruptPath, Duration: 3.0}
		spy.sourcesByID[id3] = &storage.DownloadSource{LocalPath: clip3, Duration: 3.0}

		strmRoot := t.TempDir()
		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		cfg.CnInbox = "/downloads/cn"
		cfg.CnLibrary = "/media/cn"
		cfg.Cover = config.CoverConfig{
			Enabled:        true,
			Mode:           config.CoverModeLocalStrm,
			LocalStrmRoot:  strmRoot,
			CaptureEnabled: true,
			GenerateFanart: false,
			GenerateNfo:    true,
		}
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		eng.coverSvc = cover.NewService(t.TempDir())

		plan := &resourcePlan{
			MediaType:  mediaTypeCN,
			CleanTitle: "部分失败回退测试",
			RelDir:     "部分失败回退测试",
			TargetDir:  "/media/cn/部分失败回退测试",
			Moves: []fileMovePlan{
				{Source: storage.Entry{ID: id1, Name: "v1.mp4", Size: 100 * 1024 * 1024}, TargetName: "01.mp4"},
				{Source: storage.Entry{ID: id2, Name: "v2.mp4", Size: 100 * 1024 * 1024}, TargetName: "02.mp4"},
				{Source: storage.Entry{ID: id3, Name: "v3.mp4", Size: 100 * 1024 * 1024}, TargetName: "03.mp4"},
			},
		}
		entry := storage.Entry{ID: srcDir, Name: "部分失败回退测试", IsDir: true, Mtime: settled}
		if _, err := eng.executeIngestWithCover(ctx, cfg, spy, storage.NewPacer(0, 0, 0, false, nil), entry, cnLib, "/downloads/cn/部分失败回退测试", entry.Name, plan, 0, false, "", nil, 0); err != nil {
			t.Fatalf("executeIngestWithCover error = %v", err)
		}

		localDir := filepath.Join(strmRoot, "部分失败回退测试")
		folderPoster, err := os.ReadFile(filepath.Join(localDir, "poster.jpg"))
		if err != nil {
			t.Fatalf("missing folder poster.jpg: %v", err)
		}
		p01, err := os.ReadFile(filepath.Join(localDir, "01-poster.jpg"))
		if err != nil {
			t.Fatalf("missing 01-poster.jpg: %v", err)
		}
		p02, err := os.ReadFile(filepath.Join(localDir, "02-poster.jpg"))
		if err != nil {
			t.Fatalf("expected failed video 02 to fall back to folder poster, err=%v", err)
		}
		p03, err := os.ReadFile(filepath.Join(localDir, "03-poster.jpg"))
		if err != nil {
			t.Fatalf("missing 03-poster.jpg: %v", err)
		}
		if !bytes.Equal(p02, folderPoster) {
			t.Fatalf("expected 02-poster.jpg fallback to match folder poster.jpg")
		}
		if bytes.Equal(p01, p03) {
			t.Fatalf("expected 03-poster.jpg to have its own distinct frame from 01-poster.jpg")
		}
		nfo02 := parseCNNFOFile(t, filepath.Join(localDir, "02.nfo"))
		if nfo02.Thumb != "02-poster.jpg" {
			t.Fatalf("expected 02.nfo to point <thumb> to fallback 02-poster.jpg, got %q", nfo02.Thumb)
		}
	})

	t.Run("capture_disabled_with_bundled_cover_populates_all_videos", func(t *testing.T) {
		database := newTestDB(t)
		spy := newCNCoverSpyStorage(config.Backend115)
		cnInbox := spy.ensurePath("/downloads/cn")
		cnLib := spy.ensurePath("/media/cn")

		srcDir := spy.addDir(cnInbox, "仅用包内封面合集", settled)
		id1 := spy.addFile(srcDir, "a.mp4", 100*1024*1024, settled)
		id2 := spy.addFile(srcDir, "b.mp4", 100*1024*1024, settled)
		covBytes := makeTestColorJPEG(t, 800, 600, 7)
		covID := spy.addFile(srcDir, "cover.jpg", int64(len(covBytes)), settled)
		spy.setBlob(covID, covBytes)

		strmRoot := t.TempDir()
		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		cfg.CnInbox = "/downloads/cn"
		cfg.CnLibrary = "/media/cn"
		cfg.Cover = config.CoverConfig{
			Enabled:            true,
			Mode:               config.CoverModeLocalStrm,
			LocalStrmRoot:      strmRoot,
			PreferBundledImage: true,
			CaptureEnabled:     false,
			GenerateFanart:     false,
			GenerateNfo:        true,
		}
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		eng.coverSvc = cover.NewService(t.TempDir())

		plan := &resourcePlan{
			MediaType:     mediaTypeCN,
			CleanTitle:    "仅用包内封面合集",
			RelDir:        "仅用包内封面合集",
			TargetDir:     "/media/cn/仅用包内封面合集",
			BundledImages: []storage.Entry{{ID: covID, Name: "cover.jpg", Size: int64(len(covBytes))}},
			Moves: []fileMovePlan{
				{Source: storage.Entry{ID: id1, Name: "a.mp4", Size: 100 * 1024 * 1024}, TargetName: "01.mp4"},
				{Source: storage.Entry{ID: id2, Name: "b.mp4", Size: 100 * 1024 * 1024}, TargetName: "02.mp4"},
			},
		}
		entry := storage.Entry{ID: srcDir, Name: "仅用包内封面合集", IsDir: true, Mtime: settled}
		if _, err := eng.executeIngestWithCover(ctx, cfg, spy, storage.NewPacer(0, 0, 0, false, nil), entry, cnLib, "/downloads/cn/仅用包内封面合集", entry.Name, plan, 0, false, "", nil, 0); err != nil {
			t.Fatalf("executeIngestWithCover error = %v", err)
		}

		spy.spyMu.Lock()
		gotCalls := len(spy.calls)
		spy.spyMu.Unlock()
		if gotCalls != 0 {
			t.Fatalf("expected 0 GetDownloadSource calls when CaptureEnabled=false, got %d", gotCalls)
		}

		localDir := filepath.Join(strmRoot, "仅用包内封面合集")
		folderPoster, err := os.ReadFile(filepath.Join(localDir, "poster.jpg"))
		if err != nil {
			t.Fatalf("missing poster.jpg: %v", err)
		}
		for _, stem := range []string{"01", "02"} {
			got, err := os.ReadFile(filepath.Join(localDir, stem+"-poster.jpg"))
			if err != nil || !bytes.Equal(got, folderPoster) {
				t.Fatalf("%s-poster.jpg mismatch or missing: err=%v", stem, err)
			}
		}
	})
}

func TestCNCoverMultiVideoBundledStemMatchAndStopRunError(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	t.Run("bundled_stem_match_skips_ffmpeg_for_matched_videos", func(t *testing.T) {
		clipDir := t.TempDir()
		clip2 := makeSyntheticTestMP4(t, clipDir, "c2.mp4", "testsrc=size=640x360:rate=10")

		database := newTestDB(t)
		spy := newCNCoverSpyStorage(config.Backend115)
		cnInbox := spy.ensurePath("/downloads/cn")
		cnLib := spy.ensurePath("/media/cn")

		srcDir := spy.addDir(cnInbox, "同名图片复用合集", settled)
		id1 := spy.addFile(srcDir, "01.mp4", 100*1024*1024, settled)
		id2 := spy.addFile(srcDir, "02.mp4", 100*1024*1024, settled)
		id3 := spy.addFile(srcDir, "03.mp4", 100*1024*1024, settled)
		spy.sourcesByID[id2] = &storage.DownloadSource{LocalPath: clip2, Duration: 3.0}

		img01Bytes := makeTestColorJPEG(t, 800, 600, 1)
		img03Bytes := makeTestColorJPEG(t, 800, 600, 9)
		img01ID := spy.addFile(srcDir, "01.jpg", int64(len(img01Bytes)), settled)
		img03ID := spy.addFile(srcDir, "03.jpg", int64(len(img03Bytes)), settled)
		spy.setBlob(img01ID, img01Bytes)
		spy.setBlob(img03ID, img03Bytes)

		strmRoot := t.TempDir()
		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		cfg.CnInbox = "/downloads/cn"
		cfg.CnLibrary = "/media/cn"
		cfg.Cover = config.CoverConfig{
			Enabled:            true,
			Mode:               config.CoverModeLocalStrm,
			LocalStrmRoot:      strmRoot,
			PreferBundledImage: true,
			CaptureEnabled:     true,
		}
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		eng.coverSvc = cover.NewService(t.TempDir())

		plan := &resourcePlan{
			MediaType:  mediaTypeCN,
			CleanTitle: "同名图片复用合集",
			RelDir:     "同名图片复用合集",
			TargetDir:  "/media/cn/同名图片复用合集",
			BundledImages: []storage.Entry{
				{ID: img01ID, Name: "01.jpg", Size: int64(len(img01Bytes))},
				{ID: img03ID, Name: "03.jpg", Size: int64(len(img03Bytes))},
			},
			Moves: []fileMovePlan{
				{Source: storage.Entry{ID: id1, Name: "01.mp4", Size: 100 * 1024 * 1024}, TargetName: "01.mp4"},
				{Source: storage.Entry{ID: id2, Name: "02.mp4", Size: 100 * 1024 * 1024}, TargetName: "02.mp4"},
				{Source: storage.Entry{ID: id3, Name: "03.mp4", Size: 100 * 1024 * 1024}, TargetName: "03.mp4"},
			},
		}
		entry := storage.Entry{ID: srcDir, Name: "同名图片复用合集", IsDir: true, Mtime: settled}
		if _, err := eng.executeIngestWithCover(ctx, cfg, spy, storage.NewPacer(0, 0, 0, false, nil), entry, cnLib, "/downloads/cn/同名图片复用合集", entry.Name, plan, 0, false, "", nil, 0); err != nil {
			t.Fatalf("executeIngestWithCover error = %v", err)
		}

		// Only video 02 should have requested a download source!
		spy.spyMu.Lock()
		gotCalls := slices.Clone(spy.calls)
		spy.spyMu.Unlock()
		if !slices.Equal(gotCalls, []string{id2}) {
			t.Fatalf("expected GetDownloadSource called only for unmatched video 02 (%s), got %v", id2, gotCalls)
		}
		localDir := filepath.Join(strmRoot, "同名图片复用合集")
		for _, f := range []string{"poster.jpg", "01-poster.jpg", "02-poster.jpg", "03-poster.jpg"} {
			if _, err := os.Stat(filepath.Join(localDir, f)); err != nil {
				t.Errorf("missing expected local file %s: %v", f, err)
			}
		}
	})

	t.Run("stop_run_error_aborts_remaining_get_download_source", func(t *testing.T) {
		database := newTestDB(t)
		spy := newCNCoverSpyStorage(config.Backend115)
		cnInbox := spy.ensurePath("/downloads/cn")
		cnLib := spy.ensurePath("/media/cn")

		srcDir := spy.addDir(cnInbox, "风控中止测试", settled)
		id1 := spy.addFile(srcDir, "01.mp4", 100*1024*1024, settled)
		id2 := spy.addFile(srcDir, "02.mp4", 100*1024*1024, settled)
		id3 := spy.addFile(srcDir, "03.mp4", 100*1024*1024, settled)
		spy.sourcesByID[id1] = &storage.DownloadSource{LocalPath: "dummy1.mp4", Duration: 3.0}
		spy.errByID[id2] = &storage.StopRunError{Message: "115 风控触发"}
		spy.sourcesByID[id3] = &storage.DownloadSource{LocalPath: "dummy3.mp4", Duration: 3.0}

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		cfg.CnInbox = "/downloads/cn"
		cfg.CnLibrary = "/media/cn"
		cfg.Cover = config.CoverConfig{
			Enabled:        true,
			Mode:           config.CoverModeLocalStrm,
			LocalStrmRoot:  t.TempDir(),
			CaptureEnabled: true,
		}
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		eng.coverSvc = cover.NewService(t.TempDir())
		if !eng.coverSvc.FFmpegAvailable() {
			t.Skip("ffmpeg not installed in test environment")
		}

		plan := &resourcePlan{
			MediaType:  mediaTypeCN,
			CleanTitle: "风控中止测试",
			RelDir:     "风控中止测试",
			TargetDir:  "/media/cn/风控中止测试",
			Moves: []fileMovePlan{
				{Source: storage.Entry{ID: id1, Name: "01.mp4", Size: 100 * 1024 * 1024}, TargetName: "01.mp4"},
				{Source: storage.Entry{ID: id2, Name: "02.mp4", Size: 100 * 1024 * 1024}, TargetName: "02.mp4"},
				{Source: storage.Entry{ID: id3, Name: "03.mp4", Size: 100 * 1024 * 1024}, TargetName: "03.mp4"},
			},
		}
		entry := storage.Entry{ID: srcDir, Name: "风控中止测试", IsDir: true, Mtime: settled}
		hist, err := eng.executeIngestWithCover(ctx, cfg, spy, storage.NewPacer(0, 0, 0, false, nil), entry, cnLib, "/downloads/cn/风控中止测试", entry.Name, plan, 0, false, "", nil, 0)
		var stopErr *storage.StopRunError
		if !errors.As(err, &stopErr) {
			t.Fatalf("expected *storage.StopRunError, got %v", err)
		}
		if hist == nil || hist.ID <= 0 {
			t.Fatalf("expected history persisted despite StopRunError, got %+v", hist)
		}
		spy.spyMu.Lock()
		gotCalls := slices.Clone(spy.calls)
		spy.spyMu.Unlock()
		if !slices.Equal(gotCalls, []string{id1, id2}) {
			t.Fatalf("expected GetDownloadSource to halt at id2 without querying id3, got %v", gotCalls)
		}
	})
}

func TestCNCoverSingleVideoLocalStemPosterWithoutExtraCloudUpload(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	for _, tc := range []struct {
		name             string
		mode             string
		wantLocalStem    bool
		wantCloudPoster  bool
		wantCloudStemPic bool
	}{
		{name: "local_strm", mode: config.CoverModeLocalStrm, wantLocalStem: true, wantCloudPoster: false, wantCloudStemPic: false},
		{name: "both", mode: config.CoverModeBoth, wantLocalStem: true, wantCloudPoster: true, wantCloudStemPic: false},
		{name: "cloud_only", mode: config.CoverModeCloud, wantLocalStem: false, wantCloudPoster: true, wantCloudStemPic: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := newTestDB(t)
			spy := newCNCoverSpyStorage(config.BackendCD2)
			cnInbox := spy.ensurePath("/downloads/cn")
			cnLib := spy.ensurePath("/media/cn")

			srcDir := spy.addDir(cnInbox, "单集测试作品", settled)
			vidID := spy.addFile(srcDir, "raw.mp4", 120*1024*1024, settled)
			covBytes := makeTestColorJPEG(t, 800, 600, 3)
			covID := spy.addFile(srcDir, "cover.jpg", int64(len(covBytes)), settled)
			spy.setBlob(covID, covBytes)

			strmRoot := t.TempDir()
			cfg := config.DefaultConfig()
			cfg.Backend = config.BackendCD2
			cfg.Cd2Address = "127.0.0.1:19798"
			cfg.Cd2Token = "tok"
			cfg.CnInbox = "/downloads/cn"
			cfg.CnLibrary = "/media/cn"
			cfg.Cover = config.CoverConfig{
				Enabled:            true,
				Mode:               tc.mode,
				LocalStrmRoot:      strmRoot,
				PreferBundledImage: true,
				CaptureEnabled:     false,
				GenerateFanart:     false,
				GenerateNfo:        true,
			}
			if err := database.SaveConfig(ctx, cfg); err != nil {
				t.Fatal(err)
			}

			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
				WithNowFunc(func() time.Time { return now }),
				WithOpDelayOverride(0, 0),
			)
			eng.coverSvc = cover.NewService(t.TempDir())

			plan := &resourcePlan{
				MediaType:     mediaTypeCN,
				CleanTitle:    "单集测试作品",
				RelDir:        "单集测试作品",
				TargetDir:     "/media/cn/单集测试作品",
				BundledImages: []storage.Entry{{ID: covID, Name: "cover.jpg", Size: int64(len(covBytes))}},
				Moves: []fileMovePlan{
					{Source: storage.Entry{ID: vidID, Name: "raw.mp4", Size: 120 * 1024 * 1024}, TargetName: "01.mp4"},
				},
			}
			entry := storage.Entry{ID: srcDir, Name: "单集测试作品", IsDir: true, Mtime: settled}
			if _, err := eng.executeIngestWithCover(ctx, cfg, spy, storage.NewPacer(0, 0, 0, false, nil), entry, cnLib, "/downloads/cn/单集测试作品", entry.Name, plan, 0, false, "", nil, 0); err != nil {
				t.Fatalf("executeIngestWithCover(%s) error = %v", tc.name, err)
			}

			localDir := filepath.Join(strmRoot, "单集测试作品")
			if tc.wantLocalStem {
				folderPoster, err := os.ReadFile(filepath.Join(localDir, "poster.jpg"))
				if err != nil {
					t.Fatalf("missing local poster.jpg: %v", err)
				}
				stemPoster, err := os.ReadFile(filepath.Join(localDir, "01-poster.jpg"))
				if err != nil {
					t.Fatalf("missing local 01-poster.jpg: %v", err)
				}
				if !bytes.Equal(folderPoster, stemPoster) {
					t.Fatalf("expected single-video 01-poster.jpg to reuse exact poster.jpg bytes")
				}
				if _, err := os.Stat(filepath.Join(localDir, "movie.nfo")); err != nil {
					t.Fatalf("expected local movie.nfo: %v", err)
				}
			} else {
				if _, err := os.Stat(filepath.Join(localDir, "01-poster.jpg")); !os.IsNotExist(err) {
					t.Fatalf("did not expect local 01-poster.jpg in mode %s", tc.mode)
				}
			}

			cloudNames := testNames(spy.listChildrenByPath("/media/cn/单集测试作品"))
			if got := slices.Contains(cloudNames, "poster.jpg"); got != tc.wantCloudPoster {
				t.Errorf("cloud poster.jpg present=%v, want %v (files=%v)", got, tc.wantCloudPoster, cloudNames)
			}
			if got := slices.Contains(cloudNames, "01-poster.jpg"); got != tc.wantCloudStemPic {
				t.Errorf("cloud 01-poster.jpg present=%v, want %v (files=%v)", got, tc.wantCloudStemPic, cloudNames)
			}
		})
	}
}

func TestCNCoverMultiVideoEndToEndRunOnce(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	clipDir := t.TempDir()
	clips := []string{
		makeSyntheticTestMP4(t, clipDir, "e1.mp4", "testsrc=size=640x360:rate=10"),
		makeSyntheticTestMP4(t, clipDir, "e2.mp4", "mandelbrot=size=640x360:rate=10"),
		makeSyntheticTestMP4(t, clipDir, "e3.mp4", "smptebars=size=640x360:rate=10"),
	}

	database := newTestDB(t)
	spy := newCNCoverSpyStorage(config.Backend115)
	cnInbox := spy.ensurePath("/downloads/cn")
	spy.ensurePath("/media/cn")

	dir := spy.addDir(cnInbox, "端到端多集国产测试", settled)
	for i, name := range []string{"01.mp4", "02.mp4", "03.mp4"} {
		id := spy.addFile(dir, name, 200*1024*1024, settled)
		spy.sourcesByID[id] = &storage.DownloadSource{LocalPath: clips[i], Duration: 3.0}
	}

	strmRoot := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Backend = config.Backend115
	cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
	cfg.CnInbox = "/downloads/cn"
	cfg.CnLibrary = "/media/cn"
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 50
	cfg.Cover = config.CoverConfig{
		Enabled:            true,
		Mode:               config.CoverModeBoth,
		LocalStrmRoot:      strmRoot,
		PreferBundledImage: true,
		CaptureEnabled:     true,
		CapturePercents:    []int{15, 30, 50},
		GenerateFanart:     true,
		GenerateNfo:        true,
	}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	eng.coverSvc = cover.NewService(t.TempDir())

	rec, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.CnCount != 1 {
		t.Fatalf("expected CnCount=1, got %+v", rec)
	}

	hists, err := database.ListAllHistoryForExport(ctx, db.HistoryFilter{MediaType: "cn", Action: "ingested"})
	if err != nil || len(hists) != 1 {
		t.Fatalf("expected 1 ingested history record, got len=%d err=%v", len(hists), err)
	}
	var movedVideoStems []string
	for _, kf := range hists[0].KeptFiles {
		if cleaner.IsVideo(kf) {
			movedVideoStems = append(movedVideoStems, videoStem(kf))
		}
	}
	if len(movedVideoStems) != 3 {
		t.Fatalf("expected 3 moved videos in KeptFiles, got %v", hists[0].KeptFiles)
	}

	localDir := filepath.Join(strmRoot, "端到端多集国产测试")
	if _, err := os.Stat(filepath.Join(localDir, "poster.jpg")); err != nil {
		t.Fatalf("missing local poster.jpg: %v", err)
	}
	if _, err := os.Stat(filepath.Join(localDir, "fanart.jpg")); err != nil {
		t.Fatalf("missing local fanart.jpg: %v", err)
	}
	for _, stem := range movedVideoStems {
		posterFile := fmt.Sprintf("%s-poster.jpg", stem)
		nfoFile := fmt.Sprintf("%s.nfo", stem)
		if _, err := os.Stat(filepath.Join(localDir, posterFile)); err != nil {
			t.Errorf("missing local %s: %v", posterFile, err)
		}
		nfoDoc := parseCNNFOFile(t, filepath.Join(localDir, nfoFile))
		if nfoDoc.Thumb != posterFile {
			t.Errorf("%s <thumb> = %q, want %q", nfoFile, nfoDoc.Thumb, posterFile)
		}
		if !slices.Contains(hists[0].KeptFiles, posterFile) {
			t.Errorf("KeptFiles missing %s: %v", posterFile, hists[0].KeptFiles)
		}
		if !slices.Contains(hists[0].KeptFiles, nfoFile) {
			t.Errorf("KeptFiles missing %s: %v", nfoFile, hists[0].KeptFiles)
		}
	}
}

// TestFakeEngineCoverMediaBinHelper acts as a fast deterministic fake ffmpeg/ffprobe binary when
// KURAKEEP_ENGINE_FAKE_MEDIA_DIR is set.
func TestFakeEngineCoverMediaBinHelper(t *testing.T) {
	logDir := os.Getenv("KURAKEEP_ENGINE_FAKE_MEDIA_DIR")
	if logDir == "" {
		return
	}
	dashIdx := -1
	for i, a := range os.Args {
		if a == "--" {
			dashIdx = i
			break
		}
	}
	if dashIdx < 0 || dashIdx+1 >= len(os.Args) {
		os.Exit(2)
	}
	tool := os.Args[dashIdx+1]
	toolArgs := os.Args[dashIdx+2:]
	mode := os.Getenv("KURAKEEP_ENGINE_FAKE_MEDIA_MODE")

	var inputArg, probeSize, ssStr string
	for i := 0; i < len(toolArgs); i++ {
		switch toolArgs[i] {
		case "-i":
			if i+1 < len(toolArgs) {
				inputArg = toolArgs[i+1]
			}
		case "-probesize":
			if i+1 < len(toolArgs) {
				probeSize = toolArgs[i+1]
			}
		case "-ss":
			if i+1 < len(toolArgs) {
				ssStr = toolArgs[i+1]
			}
		}
	}

	logFile := filepath.Join(logDir, fmt.Sprintf("%020d_%d_%s.log", time.Now().UnixNano(), os.Getpid(), tool))
	_ = os.WriteFile(logFile, []byte(fmt.Sprintf("%s|%s|%s|%s\n", tool, inputArg, probeSize, ssStr)), 0o644)

	if tool == "ffprobe" {
		_, _ = os.Stdout.WriteString(`{"streams":[{"width":1920,"height":1080,"codec_name":"h264","bit_rate":"5000000","duration":"120.0"}],"format":{"duration":"120.0","bit_rate":"5000000"}}`)
		os.Exit(0)
	}

	emitColorJPEG := func(seed uint8) {
		img := image.NewRGBA(image.Rect(0, 0, 640, 360))
		for y := 0; y < 360; y++ {
			for x := 0; x < 640; x++ {
				img.SetRGBA(x, y, color.RGBA{
					R: uint8((x*255/640 + int(seed)*41) % 256),
					G: uint8((y*255/360 + int(seed)*79) % 256),
					B: uint8(((x ^ y) + int(seed)*131) % 256),
					A: 255,
				})
			}
		}
		var buf bytes.Buffer
		_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
		_, _ = os.Stdout.Write(buf.Bytes())
		os.Exit(0)
	}

	switch mode {
	case "transient_retry_once":
		if strings.HasSuffix(inputArg, "/v1.mp4") {
			emitColorJPEG(11)
		}
		if strings.HasSuffix(inputArg, "/v2.mp4") {
			ssVal, err := strconv.ParseFloat(ssStr, 64)
			if probeSize == "10000000" && err == nil && ssVal <= 10.0 {
				emitColorJPEG(77)
			}
			_, _ = fmt.Fprintln(os.Stderr, "mov,mp4,m4a,3gp,3g2,mj2: moov atom not found")
			os.Exit(1)
		}
		emitColorJPEG(23)
	case "rate_limit_429":
		_, _ = fmt.Fprintln(os.Stderr, "http: Server returned 429 Too Many Requests")
		os.Exit(1)
	case "video0_ok_rest_timeout":
		if strings.HasSuffix(inputArg, "/v0.mp4") {
			emitColorJPEG(33)
		}
		_, _ = fmt.Fprintln(os.Stderr, "Error reading stream: Connection timed out")
		os.Exit(1)
	default:
		emitColorJPEG(5)
	}
}

func installFakeEngineCoverMediaBins(t *testing.T, mode string) (*cover.Service, string) {
	t.Helper()
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	logDir := t.TempDir()
	shimDir := t.TempDir()
	t.Setenv("KURAKEEP_ENGINE_FAKE_MEDIA_DIR", logDir)
	t.Setenv("KURAKEEP_ENGINE_FAKE_MEDIA_MODE", mode)

	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if filepath.Ext(selfExe) == ".exe" {
			shimPath := filepath.Join(shimDir, tool+".bat")
			script := fmt.Sprintf("@echo off\r\n\"%s\" \"-test.run=^TestFakeEngineCoverMediaBinHelper$\" -- %s %%*\r\nexit /b %%ERRORLEVEL%%\r\n", selfExe, tool)
			if err := os.WriteFile(shimPath, []byte(script), 0o755); err != nil {
				t.Fatalf("write %s shim: %v", tool, err)
			}
		} else {
			shimPath := filepath.Join(shimDir, tool)
			script := fmt.Sprintf("#!/bin/sh\nexec \"%s\" -test.run='^TestFakeEngineCoverMediaBinHelper$' -- %s \"$@\"\n", selfExe, tool)
			if err := os.WriteFile(shimPath, []byte(script), 0o755); err != nil {
				t.Fatalf("write %s shim: %v", tool, err)
			}
		}
	}

	origPath := os.Getenv("PATH")
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+origPath)
	return cover.NewService(t.TempDir()), logDir
}

type fakeMediaCall struct {
	Tool      string
	Input     string
	ProbeSize string
	SS        string
}

func readFakeMediaCalls(t *testing.T, logDir string) []fakeMediaCall {
	t.Helper()
	entries, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatalf("read fake media log dir: %v", err)
	}
	var calls []fakeMediaCall
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".log") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(logDir, ent.Name()))
		if err != nil {
			continue
		}
		parts := strings.Split(strings.TrimSpace(string(raw)), "|")
		if len(parts) < 4 {
			continue
		}
		calls = append(calls, fakeMediaCall{
			Tool:      parts[0],
			Input:     parts[1],
			ProbeSize: parts[2],
			SS:        parts[3],
		})
	}
	return calls
}

func TestCNCoverMulti_TransientErrorRetriesOnceWithURLRefreshAndSucceeds(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	coverSvc, logDir := installFakeEngineCoverMediaBins(t, "transient_retry_once")

	database := newTestDB(t)
	spy := newCNCoverSpyStorage(config.BackendCD2)
	spy.delay = 10 * time.Millisecond
	cnInbox := spy.ensurePath("/downloads/cn")
	cnLib := spy.ensurePath("/media/cn")

	srcDir := spy.addDir(cnInbox, "瞬时失败重试合集", settled)
	id1 := spy.addFile(srcDir, "v1.mp4", 300*1024*1024, settled)
	id2 := spy.addFile(srcDir, "v2.mp4", 300*1024*1024, settled)
	movedID1 := "/media/cn/瞬时失败重试合集/01.mp4"
	movedID2 := "/media/cn/瞬时失败重试合集/02.mp4"
	spy.sourcesByID[movedID1] = &storage.DownloadSource{URL: "http://127.0.0.1:19798/v1.mp4", Duration: 120.0}
	spy.sourcesByID[movedID2] = &storage.DownloadSource{URL: "http://127.0.0.1:19798/v2.mp4", Duration: 120.0}

	strmRoot := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.CnInbox = "/downloads/cn"
	cfg.CnLibrary = "/media/cn"
	cfg.Cover = config.CoverConfig{
		Enabled:            true,
		Mode:               config.CoverModeLocalStrm,
		LocalStrmRoot:      strmRoot,
		PreferBundledImage: false,
		CaptureEnabled:     true,
		CapturePercents:    []int{15, 30, 50},
		GenerateFanart:     false,
		GenerateNfo:        true,
		AntiFakeEnabled:    false,
	}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
		WithCoverService(coverSvc),
	)

	runRec := &db.RunRecord{StartedAt: now.Unix(), Status: "running", Trigger: "test"}
	if err := database.CreateRun(ctx, runRec); err != nil {
		t.Fatal(err)
	}

	plan := &resourcePlan{
		MediaType:  mediaTypeCN,
		CleanTitle: "瞬时失败重试合集",
		RelDir:     "瞬时失败重试合集",
		TargetDir:  "/media/cn/瞬时失败重试合集",
		Moves: []fileMovePlan{
			{Source: storage.Entry{ID: id1, Name: "v1.mp4", Size: 300 * 1024 * 1024}, TargetName: "01.mp4"},
			{Source: storage.Entry{ID: id2, Name: "v2.mp4", Size: 300 * 1024 * 1024}, TargetName: "02.mp4"},
		},
	}
	entry := storage.Entry{ID: srcDir, Name: "瞬时失败重试合集", IsDir: true, Mtime: settled}
	if _, err := eng.executeIngestWithCover(ctx, cfg, spy, storage.NewPacer(0, 0, 0, false, nil), entry, cnLib, "/downloads/cn/瞬时失败重试合集", entry.Name, plan, runRec.ID, false, "", nil, 0); err != nil {
		t.Fatalf("executeIngestWithCover error = %v", err)
	}

	// 1. GetDownloadSource stayed strictly serialized (maxActive == 1) and refreshed movedID2 exactly once.
	if got := spy.maxActive.Load(); got != 1 {
		t.Fatalf("GetDownloadSource maxActive = %d, want 1", got)
	}
	if got := spy.getSourceCallsFor(movedID1); got != 1 {
		t.Fatalf("GetDownloadSource calls for movedID1 = %d, want 1", got)
	}
	if got := spy.getSourceCallsFor(movedID2); got != 2 {
		t.Fatalf("GetDownloadSource calls for movedID2 = %d, want 2 (initial + 1 refresh)", got)
	}
	if got := spy.totalInvalidateCalls(); got < 1 {
		t.Fatalf("InvalidateDirectURL calls = %d, want >= 1", got)
	}
	spy.spyMu.Lock()
	invCalls := slices.Clone(spy.invalidateCalls)
	spy.spyMu.Unlock()
	if invCalls[0].FileID != movedID2 || invCalls[0].FilePath != movedID2 {
		t.Fatalf("expected InvalidateDirectURL for %s, got %+v", movedID2, invCalls[0])
	}

	// 2. Verify video 2 got its own distinct cover (not a fallback copy of video 1's cover).
	localDir := filepath.Join(strmRoot, "瞬时失败重试合集")
	p01, err := os.ReadFile(filepath.Join(localDir, "01-poster.jpg"))
	if err != nil || len(p01) == 0 {
		t.Fatalf("missing 01-poster.jpg: %v", err)
	}
	p02, err := os.ReadFile(filepath.Join(localDir, "02-poster.jpg"))
	if err != nil || len(p02) == 0 {
		t.Fatalf("missing 02-poster.jpg: %v", err)
	}
	if bytes.Equal(p01, p02) {
		t.Fatalf("expected 02-poster.jpg to contain its own retried frame, not fallback copy of 01-poster.jpg")
	}

	// 3. Verify fake ffmpeg received a retry call for v2.mp4 with -probesize 10000000 and -ss <= 10.
	calls := readFakeMediaCalls(t, logDir)
	var sawLargerProbeShallowRetry bool
	for _, c := range calls {
		if c.Tool == "ffmpeg" && strings.HasSuffix(c.Input, "/v2.mp4") && c.ProbeSize == "10000000" {
			if ssVal, err := strconv.ParseFloat(c.SS, 64); err == nil && ssVal <= 10.0 {
				sawLargerProbeShallowRetry = true
			}
		}
	}
	if !sawLargerProbeShallowRetry {
		t.Fatalf("expected retry ffmpeg call for v2.mp4 with -probesize 10000000 and -ss <= 10, got calls=%+v", calls)
	}

	// 4. Verify retry completion INFO log was emitted.
	logs, err := database.QueryLogsForRun(ctx, 200, "", "", runRec.ID)
	if err != nil {
		t.Fatalf("QueryLogsForRun: %v", err)
	}
	var sawRetryLog bool
	for _, lg := range logs {
		if strings.Contains(lg.Message, "视频封面重试抽帧完成") {
			sawRetryLog = true
			break
		}
	}
	if !sawRetryLog {
		t.Errorf("expected INFO log '视频封面重试抽帧完成'")
	}
}

func TestCNCoverMulti_RateLimitNeverRetriesAndTripsCircuitBreaker(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	coverSvc, logDir := installFakeEngineCoverMediaBins(t, "rate_limit_429")

	database := newTestDB(t)
	spy := newCNCoverSpyStorage(config.Backend115)
	cnInbox := spy.ensurePath("/downloads/cn")
	cnLib := spy.ensurePath("/media/cn")

	srcDir := spy.addDir(cnInbox, "限流熔断测试合集", settled)
	moves := make([]fileMovePlan, 0, 6)
	videoIDs := make([]string, 0, 6)
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("%02d.mp4", i+1)
		id := spy.addFile(srcDir, name, 200*1024*1024, settled)
		videoIDs = append(videoIDs, id)
		spy.sourcesByID[id] = &storage.DownloadSource{
			URL:      fmt.Sprintf("http://127.0.0.1:19798/v%d.mp4", i),
			Duration: 120.0,
		}
		moves = append(moves, fileMovePlan{
			Source:     storage.Entry{ID: id, Name: name, Size: 200 * 1024 * 1024},
			TargetName: name,
		})
	}

	strmRoot := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Backend = config.Backend115
	cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
	cfg.CnInbox = "/downloads/cn"
	cfg.CnLibrary = "/media/cn"
	cfg.Cover = config.CoverConfig{
		Enabled:            true,
		Mode:               config.CoverModeLocalStrm,
		LocalStrmRoot:      strmRoot,
		PreferBundledImage: false,
		CaptureEnabled:     true,
		CapturePercents:    []int{15, 30, 50},
		GenerateFanart:     false,
		GenerateNfo:        true,
		AntiFakeEnabled:    false,
	}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
		WithCoverService(coverSvc),
	)

	runRec := &db.RunRecord{StartedAt: now.Unix(), Status: "running", Trigger: "test"}
	if err := database.CreateRun(ctx, runRec); err != nil {
		t.Fatal(err)
	}

	plan := &resourcePlan{
		MediaType:  mediaTypeCN,
		CleanTitle: "限流熔断测试合集",
		RelDir:     "限流熔断测试合集",
		TargetDir:  "/media/cn/限流熔断测试合集",
		Moves:      moves,
	}
	entry := storage.Entry{ID: srcDir, Name: "限流熔断测试合集", IsDir: true, Mtime: settled}
	hist, err := eng.executeIngestWithCover(ctx, cfg, spy, storage.NewPacer(0, 0, 0, false, nil), entry, cnLib, "/downloads/cn/限流熔断测试合集", entry.Name, plan, runRec.ID, false, "", nil, 0)
	if err != nil {
		t.Fatalf("executeIngestWithCover should succeed cleanly when circuit breaker trips, got err = %v", err)
	}
	if hist == nil || hist.ID <= 0 {
		t.Fatalf("expected history item persisted, got %+v", hist)
	}

	// 1. No video retried: <= 1 GetDownloadSource call per video and 0 InvalidateDirectURL calls.
	if got := spy.totalInvalidateCalls(); got != 0 {
		t.Fatalf("expected 0 InvalidateDirectURL calls on HTTP 429 rate limit, got %d", got)
	}
	for _, id := range videoIDs {
		if n := spy.getSourceCallsFor(id); n > 1 {
			t.Fatalf("video %s had %d GetDownloadSource calls, want <= 1 (never retry rate limit)", id, n)
		}
	}
	if totalSrc := spy.totalGetSourceCalls(); totalSrc < 3 || totalSrc > 4 {
		t.Fatalf("total GetDownloadSource calls = %d, want in [3,4] after 3 consecutive 429 trips breaker", totalSrc)
	}

	// 2. Total ffmpeg calls <= 4 and each attempted video called ffmpeg at most once.
	calls := readFakeMediaCalls(t, logDir)
	ffmpegCalls := 0
	ffmpegByInput := make(map[string]int)
	for _, c := range calls {
		if c.Tool == "ffmpeg" {
			ffmpegCalls++
			ffmpegByInput[c.Input]++
		}
	}
	if ffmpegCalls < 3 || ffmpegCalls > 4 {
		t.Fatalf("total ffmpeg calls = %d, want in [3,4] (calls=%+v)", ffmpegCalls, calls)
	}
	for inp, cnt := range ffmpegByInput {
		if cnt > 1 {
			t.Fatalf("ffmpeg called %d times for %s on 429 rate limit, want <= 1", cnt, inp)
		}
	}

	// 3. Verify circuit breaker WARN log emitted exactly once.
	logs, err := database.QueryLogsForRun(ctx, 200, "", "", runRec.ID)
	if err != nil {
		t.Fatalf("QueryLogsForRun: %v", err)
	}
	breakerWarnCount := 0
	for _, lg := range logs {
		if lg.Level == "WARN" && strings.Contains(lg.Message, "连续触发远端抽帧限流或超时，为保护网盘风控已暂停剩余") {
			breakerWarnCount++
		}
	}
	if breakerWarnCount != 1 {
		t.Fatalf("expected exactly 1 circuit breaker WARN log, got %d", breakerWarnCount)
	}
}

func TestCNCoverMulti_ConsecutiveTimeoutsTripCircuitBreakerAndReuseMainCover(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	coverSvc, _ := installFakeEngineCoverMediaBins(t, "video0_ok_rest_timeout")

	database := newTestDB(t)
	spy := newCNCoverSpyStorage(config.Backend115)
	cnInbox := spy.ensurePath("/downloads/cn")
	cnLib := spy.ensurePath("/media/cn")

	srcDir := spy.addDir(cnInbox, "连续超时熔断复用主封面", settled)
	moves := make([]fileMovePlan, 0, 8)
	for i := 0; i < 8; i++ {
		name := fmt.Sprintf("%02d.mp4", i+1)
		id := spy.addFile(srcDir, name, 200*1024*1024, settled)
		spy.sourcesByID[id] = &storage.DownloadSource{
			URL:      fmt.Sprintf("http://127.0.0.1:19798/v%d.mp4", i),
			Duration: 120.0,
		}
		moves = append(moves, fileMovePlan{
			Source:     storage.Entry{ID: id, Name: name, Size: 200 * 1024 * 1024},
			TargetName: name,
		})
	}

	strmRoot := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Backend = config.Backend115
	cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
	cfg.CnInbox = "/downloads/cn"
	cfg.CnLibrary = "/media/cn"
	cfg.Cover = config.CoverConfig{
		Enabled:            true,
		Mode:               config.CoverModeLocalStrm,
		LocalStrmRoot:      strmRoot,
		PreferBundledImage: false,
		CaptureEnabled:     true,
		CapturePercents:    []int{15, 30, 50},
		GenerateFanart:     false,
		GenerateNfo:        true,
		AntiFakeEnabled:    false,
	}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return spy, nil }),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
		WithCoverService(coverSvc),
	)

	runRec := &db.RunRecord{StartedAt: now.Unix(), Status: "running", Trigger: "test"}
	if err := database.CreateRun(ctx, runRec); err != nil {
		t.Fatal(err)
	}

	plan := &resourcePlan{
		MediaType:  mediaTypeCN,
		CleanTitle: "连续超时熔断复用主封面",
		RelDir:     "连续超时熔断复用主封面",
		TargetDir:  "/media/cn/连续超时熔断复用主封面",
		Moves:      moves,
	}
	entry := storage.Entry{ID: srcDir, Name: "连续超时熔断复用主封面", IsDir: true, Mtime: settled}
	hist, err := eng.executeIngestWithCover(ctx, cfg, spy, storage.NewPacer(0, 0, 0, false, nil), entry, cnLib, "/downloads/cn/连续超时熔断复用主封面", entry.Name, plan, runRec.ID, false, "", nil, 0)
	if err != nil {
		t.Fatalf("executeIngestWithCover error = %v", err)
	}
	if hist == nil || hist.ID <= 0 {
		t.Fatalf("expected persisted history item, got %+v", hist)
	}

	// 1. Breaker tripped after 5 consecutive failures, so fewer than all 8 distinct videos were fetched.
	if distinct := spy.distinctGetSourceFileIDs(); distinct >= 8 {
		t.Fatalf("expected circuit breaker to skip remaining videos, but all %d distinct videos were fetched", distinct)
	}
	// Batch retries are strictly capped at maxBatchRetries = min(10, max(2, 8/5)) = 2.
	if inv := spy.totalInvalidateCalls(); inv > 2 {
		t.Fatalf("expected bounded batch retries <= 2 (InvalidateDirectURL calls), got %d", inv)
	}

	// 2. Main poster.jpg exists and ALL 8 videos (including skipped ones) received <stem>-poster.jpg reusing main cover.
	localDir := filepath.Join(strmRoot, "连续超时熔断复用主封面")
	mainPoster, err := os.ReadFile(filepath.Join(localDir, "poster.jpg"))
	if err != nil || len(mainPoster) == 0 {
		t.Fatalf("missing main poster.jpg: err=%v", err)
	}
	for i := 1; i <= 8; i++ {
		pName := fmt.Sprintf("%02d-poster.jpg", i)
		pBytes, err := os.ReadFile(filepath.Join(localDir, pName))
		if err != nil || len(pBytes) == 0 {
			t.Fatalf("missing fallback %s: err=%v", pName, err)
		}
		if !bytes.Equal(pBytes, mainPoster) {
			t.Errorf("expected %s to reuse main poster.jpg bytes", pName)
		}
	}

	// 3. Breaker warning log emitted exactly once.
	logs, err := database.QueryLogsForRun(ctx, 200, "", "", runRec.ID)
	if err != nil {
		t.Fatalf("QueryLogsForRun: %v", err)
	}
	breakerWarnCount := 0
	for _, lg := range logs {
		if lg.Level == "WARN" && strings.Contains(lg.Message, "连续触发远端抽帧限流或超时，为保护网盘风控已暂停剩余") {
			breakerWarnCount++
		}
	}
	if breakerWarnCount != 1 {
		t.Fatalf("expected exactly 1 circuit breaker WARN log, got %d", breakerWarnCount)
	}
}
