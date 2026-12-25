package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestLowBandwidthBuildCoverCaptureOptions(t *testing.T) {
	t.Run("low_bandwidth_default_offset_when_zero_or_negative", func(t *testing.T) {
		for _, offsetSec := range []int{0, -5} {
			opts := buildCoverCaptureOptions(config.CoverConfig{
				CaptureLowBandwidth: true,
				CaptureOffsetSec:    offsetSec,
				AntiFakeEnabled:     true,
			}, true, false)
			if opts.FixedOffsetSec == nil {
				t.Fatalf("offsetSec=%d: expected non-nil FixedOffsetSec", offsetSec)
			}
			if *opts.FixedOffsetSec != 10.0 {
				t.Fatalf("offsetSec=%d: FixedOffsetSec = %.3f, want 10.000", offsetSec, *opts.FixedOffsetSec)
			}
			if opts.CheckAntiFake {
				t.Fatalf("offsetSec=%d: expected CheckAntiFake=false in low-bandwidth mode", offsetSec)
			}
			if !opts.SkipProbeIfDurationKnown {
				t.Fatalf("offsetSec=%d: expected SkipProbeIfDurationKnown=true in low-bandwidth mode", offsetSec)
			}
		}
	})

	t.Run("low_bandwidth_custom_offset_15", func(t *testing.T) {
		opts := buildCoverCaptureOptions(config.CoverConfig{
			CaptureLowBandwidth: true,
			CaptureOffsetSec:    15,
			AntiFakeEnabled:     true,
		}, true, false)
		if opts.FixedOffsetSec == nil || *opts.FixedOffsetSec != 15.0 {
			t.Fatalf("FixedOffsetSec = %v, want 15.0", opts.FixedOffsetSec)
		}
		if opts.CheckAntiFake {
			t.Fatalf("expected CheckAntiFake=false")
		}
		if !opts.SkipProbeIfDurationKnown {
			t.Fatalf("expected SkipProbeIfDurationKnown=true")
		}
	})

	t.Run("low_bandwidth_clamps_offset_above_600", func(t *testing.T) {
		opts := buildCoverCaptureOptions(config.CoverConfig{
			CaptureLowBandwidth: true,
			CaptureOffsetSec:    999,
			AntiFakeEnabled:     false,
		}, false, false)
		if opts.FixedOffsetSec == nil || *opts.FixedOffsetSec != 600.0 {
			t.Fatalf("FixedOffsetSec = %v, want 600.0", opts.FixedOffsetSec)
		}
		if opts.CheckAntiFake {
			t.Fatalf("expected CheckAntiFake=false")
		}
		if !opts.SkipProbeIfDurationKnown {
			t.Fatalf("expected SkipProbeIfDurationKnown=true")
		}
	})

	t.Run("standard_mode_respects_anti_fake_and_skip_probe", func(t *testing.T) {
		opts1 := buildCoverCaptureOptions(config.CoverConfig{
			CaptureLowBandwidth: false,
			CaptureOffsetSec:    15,
			AntiFakeEnabled:     true,
		}, true, false)
		if opts1.FixedOffsetSec != nil {
			t.Fatalf("expected nil FixedOffsetSec, got %v", *opts1.FixedOffsetSec)
		}
		if !opts1.CheckAntiFake {
			t.Fatalf("expected CheckAntiFake=true when allowAntiFake && AntiFakeEnabled")
		}
		if opts1.SkipProbeIfDurationKnown {
			t.Fatalf("expected SkipProbeIfDurationKnown=false")
		}

		opts2 := buildCoverCaptureOptions(config.CoverConfig{
			CaptureLowBandwidth: false,
			AntiFakeEnabled:     true,
		}, false, true)
		if opts2.FixedOffsetSec != nil {
			t.Fatalf("expected nil FixedOffsetSec, got %v", *opts2.FixedOffsetSec)
		}
		if opts2.CheckAntiFake {
			t.Fatalf("expected CheckAntiFake=false when allowAntiFake=false")
		}
		if !opts2.SkipProbeIfDurationKnown {
			t.Fatalf("expected SkipProbeIfDurationKnown=true")
		}

		opts3 := buildCoverCaptureOptions(config.CoverConfig{
			CaptureLowBandwidth: false,
			AntiFakeEnabled:     false,
		}, true, false)
		if opts3.CheckAntiFake {
			t.Fatalf("expected CheckAntiFake=false when AntiFakeEnabled=false")
		}
	})
}

func TestLowBandwidthSingleVideoIngestSkipsFFprobeAndUsesCustomOffset(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	coverSvc, logDir := installFakeEngineCoverMediaBins(t, "default")

	database := newTestDB(t)
	spy := newCNCoverSpyStorage(config.BackendCD2)
	cnInbox := spy.ensurePath("/downloads/cn")
	cnLib := spy.ensurePath("/media/cn")

	vidID := spy.addFile(cnInbox, "省流测试影片.mp4", 500*1024*1024, settled)
	movedID := "/media/cn/省流测试影片/省流测试影片.mp4"
	spy.sourcesByID[movedID] = &storage.DownloadSource{
		URL: "http://127.0.0.1:19798/lowbw.mp4",
	}

	strmRoot := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.CnInbox = "/downloads/cn"
	cfg.CnLibrary = "/media/cn"
	cfg.Cover = config.CoverConfig{
		Enabled:             true,
		Mode:                config.CoverModeLocalStrm,
		LocalStrmRoot:       strmRoot,
		PreferBundledImage:  false,
		CaptureEnabled:      true,
		CaptureLowBandwidth: true,
		CaptureOffsetSec:    15,
		CapturePercents:     []int{15, 30, 50},
		GenerateFanart:      false,
		GenerateNfo:         true,
		AntiFakeEnabled:     true,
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

	entry := storage.Entry{ID: vidID, Name: "省流测试影片.mp4", IsDir: false, Size: 500 * 1024 * 1024, Mtime: settled}
	plan := &resourcePlan{
		MediaType:  mediaTypeCN,
		CleanTitle: "省流测试影片",
		RelDir:     "省流测试影片",
		TargetDir:  "/media/cn/省流测试影片",
		Moves: []fileMovePlan{
			{Source: entry, TargetName: "省流测试影片.mp4"},
		},
	}

	hist, err := eng.executeIngestWithCover(ctx, cfg, spy, storage.NewPacer(0, 0, 0, false, nil), entry, cnLib, "/downloads/cn/省流测试影片.mp4", entry.Name, plan, runRec.ID, false, "", nil, 0)
	if err != nil {
		t.Fatalf("executeIngestWithCover error = %v", err)
	}
	if hist == nil || hist.CoverSource != "ffmpeg" {
		t.Fatalf("expected ffmpeg cover, got hist=%+v", hist)
	}

	calls := readFakeMediaCalls(t, logDir)
	ffprobeCount := 0
	ffmpegCount := 0
	sawCustomOffset := false
	for _, c := range calls {
		switch c.Tool {
		case "ffprobe":
			ffprobeCount++
		case "ffmpeg":
			ffmpegCount++
			if c.SS == "15.000" {
				sawCustomOffset = true
			}
		}
	}
	if ffprobeCount != 0 {
		t.Fatalf("expected 0 ffprobe calls in low-bandwidth mode, got %d (calls=%+v)", ffprobeCount, calls)
	}
	if ffmpegCount != 1 {
		t.Fatalf("expected 1 ffmpeg call in low-bandwidth mode, got %d (calls=%+v)", ffmpegCount, calls)
	}
	if !sawCustomOffset {
		t.Fatalf("expected ffmpeg -ss 15.000, got calls=%+v", calls)
	}

	localDir := filepath.Join(strmRoot, "省流测试影片")
	if _, err := os.Stat(filepath.Join(localDir, "poster.jpg")); err != nil {
		t.Fatalf("missing local poster.jpg: %v", err)
	}
	if _, err := os.Stat(filepath.Join(localDir, "movie.nfo")); err != nil {
		t.Fatalf("missing local movie.nfo: %v", err)
	}

	logs, err := database.QueryLogsForRun(ctx, 100, "", "", runRec.ID)
	if err != nil {
		t.Fatalf("QueryLogsForRun: %v", err)
	}
	var sawLowBWLog bool
	for _, lg := range logs {
		if strings.Contains(lg.Message, "远程省流抽帧完成 (15.0s)") {
			sawLowBWLog = true
			break
		}
	}
	if !sawLowBWLog {
		t.Errorf("expected low-bandwidth INFO log containing '远程省流抽帧完成 (15.0s)'")
	}
}

func TestSharedSeriesSingleVideoIndependentNFOAndPoster(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	settled := now.Add(-30 * time.Minute).Unix()

	coverSvc, _ := installFakeEngineCoverMediaBins(t, "default")

	database := newTestDB(t)
	spy := newCNCoverSpyStorage(config.BackendCD2)
	cnInbox := spy.ensurePath("/downloads/cn")
	cnLib := spy.ensurePath("/library/cn")

	strmRoot := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.CnInbox = "/downloads/cn"
	cfg.CnLibrary = "/library/cn"
	cfg.Cover = config.CoverConfig{
		Enabled:             true,
		Mode:                config.CoverModeBoth,
		LocalStrmRoot:       strmRoot,
		PreferBundledImage:  false,
		CaptureEnabled:      true,
		CaptureLowBandwidth: true,
		CaptureOffsetSec:    10,
		GenerateFanart:      false,
		GenerateNfo:         true,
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
	pacer := storage.NewPacer(0, 0, 0, false, nil)

	// 1. Ingest episode 1 ("86.mp4") into shared series dir /library/cn/丝足玩家
	ep1ID := spy.addFile(cnInbox, "86.mp4", 200*1024*1024, settled)
	spy.sourcesByID["/library/cn/丝足玩家/86.mp4"] = &storage.DownloadSource{
		URL: "http://127.0.0.1:19798/ep86.mp4",
	}
	ep1Entry := storage.Entry{ID: ep1ID, Name: "86.mp4", IsDir: false, Size: 200 * 1024 * 1024, Mtime: settled}
	ep1Plan := &resourcePlan{
		MediaType:  mediaTypeCN,
		CleanTitle: "丝足玩家",
		RelDir:     "丝足玩家",
		TargetDir:  "/library/cn/丝足玩家",
		Moves: []fileMovePlan{
			{Source: ep1Entry, TargetName: "86.mp4"},
		},
	}
	hist1, err := eng.executeIngestWithCover(ctx, cfg, spy, pacer, ep1Entry, cnLib, "/downloads/cn/86.mp4", ep1Entry.Name, ep1Plan, 0, false, "", nil, 0)
	if err != nil {
		t.Fatalf("episode 1 executeIngestWithCover error = %v", err)
	}

	// 2. Later ingest episode 2 ("瑜伽人妻日常.mp4") into the exact same directory /library/cn/丝足玩家
	ep2ID := spy.addFile(cnInbox, "瑜伽人妻日常.mp4", 220*1024*1024, settled)
	spy.sourcesByID["/library/cn/丝足玩家/瑜伽人妻日常.mp4"] = &storage.DownloadSource{
		URL: "http://127.0.0.1:19798/ep_yoga.mp4",
	}
	ep2Entry := storage.Entry{ID: ep2ID, Name: "瑜伽人妻日常.mp4", IsDir: false, Size: 220 * 1024 * 1024, Mtime: settled}
	ep2Plan := &resourcePlan{
		MediaType:  mediaTypeCN,
		CleanTitle: "丝足玩家",
		RelDir:     "丝足玩家",
		TargetDir:  "/library/cn/丝足玩家",
		Moves: []fileMovePlan{
			{Source: ep2Entry, TargetName: "瑜伽人妻日常.mp4"},
		},
	}
	hist2, err := eng.executeIngestWithCover(ctx, cfg, spy, pacer, ep2Entry, cnLib, "/downloads/cn/瑜伽人妻日常.mp4", ep2Entry.Name, ep2Plan, 0, false, "", nil, 0)
	if err != nil {
		t.Fatalf("episode 2 executeIngestWithCover error = %v", err)
	}

	// Verify shared series local STRM files: independent NFO + independent poster per episode, NO movie.nfo.
	seriesLocalDir := filepath.Join(strmRoot, "丝足玩家")
	if _, err := os.Stat(filepath.Join(seriesLocalDir, "movie.nfo")); !os.IsNotExist(err) {
		t.Fatalf("shared series single-video ingest must not write movie.nfo, stat err = %v", err)
	}
	for _, wantFile := range []string{"poster.jpg", "86-poster.jpg", "86.nfo", "瑜伽人妻日常-poster.jpg", "瑜伽人妻日常.nfo"} {
		data, err := os.ReadFile(filepath.Join(seriesLocalDir, wantFile))
		if err != nil || len(data) == 0 {
			t.Fatalf("missing or empty local file %s: err=%v", wantFile, err)
		}
	}

	nfo1 := parseCNNFOFile(t, filepath.Join(seriesLocalDir, "86.nfo"))
	if nfo1.Title != "丝足玩家 86" {
		t.Errorf("86.nfo Title = %q, want %q", nfo1.Title, "丝足玩家 86")
	}
	if nfo1.Thumb != "86-poster.jpg" {
		t.Errorf("86.nfo Thumb = %q, want %q", nfo1.Thumb, "86-poster.jpg")
	}

	nfo2 := parseCNNFOFile(t, filepath.Join(seriesLocalDir, "瑜伽人妻日常.nfo"))
	if nfo2.Title != "丝足玩家 瑜伽人妻日常" {
		t.Errorf("瑜伽人妻日常.nfo Title = %q, want %q", nfo2.Title, "丝足玩家 瑜伽人妻日常")
	}
	if nfo2.Thumb != "瑜伽人妻日常-poster.jpg" {
		t.Errorf("瑜伽人妻日常.nfo Thumb = %q, want %q", nfo2.Thumb, "瑜伽人妻日常-poster.jpg")
	}

	// Verify cloud directory also received both episodes' independent posters and NFOs, and hist.KeptFiles recorded them.
	cloudSeriesNames := testNames(spy.listChildrenByPath("/library/cn/丝足玩家"))
	for _, wantCloud := range []string{"poster.jpg", "86.mp4", "86-poster.jpg", "86.nfo", "瑜伽人妻日常.mp4", "瑜伽人妻日常-poster.jpg", "瑜伽人妻日常.nfo"} {
		if !slices.Contains(cloudSeriesNames, wantCloud) {
			t.Errorf("cloud series dir missing %s: got %v", wantCloud, cloudSeriesNames)
		}
	}
	if slices.Contains(cloudSeriesNames, "movie.nfo") {
		t.Errorf("cloud series dir must not contain movie.nfo: got %v", cloudSeriesNames)
	}
	for _, wantKept := range []string{"poster.jpg", "86-poster.jpg", "86.nfo"} {
		if !slices.Contains(hist1.KeptFiles, wantKept) {
			t.Errorf("hist1.KeptFiles missing %s: got %v", wantKept, hist1.KeptFiles)
		}
	}
	for _, wantKept := range []string{"poster.jpg", "瑜伽人妻日常-poster.jpg", "瑜伽人妻日常.nfo"} {
		if !slices.Contains(hist2.KeptFiles, wantKept) {
			t.Errorf("hist2.KeptFiles missing %s: got %v", wantKept, hist2.KeptFiles)
		}
	}

	// 3. Regular standalone single video ("精彩大片/精彩大片.mp4") must still write movie.nfo and not upload <stem>-poster.jpg to cloud.
	stdID := spy.addFile(cnInbox, "精彩大片.mp4", 300*1024*1024, settled)
	spy.sourcesByID["/library/cn/精彩大片/精彩大片.mp4"] = &storage.DownloadSource{
		URL: "http://127.0.0.1:19798/standalone.mp4",
	}
	stdEntry := storage.Entry{ID: stdID, Name: "精彩大片.mp4", IsDir: false, Size: 300 * 1024 * 1024, Mtime: settled}
	stdPlan := &resourcePlan{
		MediaType:  mediaTypeCN,
		CleanTitle: "精彩大片",
		RelDir:     "精彩大片",
		TargetDir:  "/library/cn/精彩大片",
		Moves: []fileMovePlan{
			{Source: stdEntry, TargetName: "精彩大片.mp4"},
		},
	}
	if _, err := eng.executeIngestWithCover(ctx, cfg, spy, pacer, stdEntry, cnLib, "/downloads/cn/精彩大片.mp4", stdEntry.Name, stdPlan, 0, false, "", nil, 0); err != nil {
		t.Fatalf("standalone single video executeIngestWithCover error = %v", err)
	}

	stdLocalDir := filepath.Join(strmRoot, "精彩大片")
	stdNFO := parseCNNFOFile(t, filepath.Join(stdLocalDir, "movie.nfo"))
	if stdNFO.Title != "精彩大片" {
		t.Errorf("standalone movie.nfo Title = %q, want %q", stdNFO.Title, "精彩大片")
	}
	if stdNFO.Thumb != "poster.jpg" {
		t.Errorf("standalone movie.nfo Thumb = %q, want poster.jpg", stdNFO.Thumb)
	}
	if _, err := os.Stat(filepath.Join(stdLocalDir, "精彩大片.nfo")); !os.IsNotExist(err) {
		t.Fatalf("standalone single video should write movie.nfo, not 精彩大片.nfo (stat err=%v)", err)
	}
	stdPoster, err := os.ReadFile(filepath.Join(stdLocalDir, "poster.jpg"))
	if err != nil || len(stdPoster) == 0 {
		t.Fatalf("missing standalone local poster.jpg: %v", err)
	}
	stdStemPoster, err := os.ReadFile(filepath.Join(stdLocalDir, "精彩大片-poster.jpg"))
	if err != nil || !bytes.Equal(stdPoster, stdStemPoster) {
		t.Fatalf("expected standalone local 精彩大片-poster.jpg to match poster.jpg: err=%v", err)
	}
	stdCloudNames := testNames(spy.listChildrenByPath("/library/cn/精彩大片"))
	if !slices.Contains(stdCloudNames, "movie.nfo") || !slices.Contains(stdCloudNames, "poster.jpg") {
		t.Errorf("standalone cloud dir missing movie.nfo or poster.jpg: %v", stdCloudNames)
	}
	if slices.Contains(stdCloudNames, "精彩大片-poster.jpg") {
		t.Errorf("standalone cloud dir should not upload extra 精彩大片-poster.jpg: %v", stdCloudNames)
	}
}
