package library

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

type fallbackStubSubtitleProvider struct {
	name      string
	results   []subtitle.Result
	payloads  map[string][]byte
	downloads atomic.Int32
}

func (p *fallbackStubSubtitleProvider) Name() string { return p.name }

func (p *fallbackStubSubtitleProvider) Search(context.Context, subtitle.Query) ([]subtitle.Result, error) {
	return p.results, nil
}

func (p *fallbackStubSubtitleProvider) Download(_ context.Context, r subtitle.Result) ([]byte, string, error) {
	p.downloads.Add(1)
	return p.payloads[r.ID], r.Filename, nil
}

func TestBackfillMissingSubtitleItemFallbackAcrossCandidates(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	libRoot := filepath.Join(t.TempDir(), "jav")
	workDir := filepath.Join(libRoot, "ActorA", "FNS-154")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "FNS-154.mp4"), []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}

	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = libRoot
	cfg.Categories = []config.CategoryConfig{
		{ID: "jav", Name: "日区", Enabled: true, LibraryDir: libRoot},
	}
	cfg.Subtitle.Enabled = true
	cfg.Subtitle.OnlineEnabled = true
	cfg.Subtitle.OnlineProviders = []string{"xunlei", "subtitlecat"}
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	corruptBytes := []byte{0x00, 0xFF, 0x81, 0x01, 0x02, 0xFE, 0x80, 0x90, 0xA0, 0x03, 0x04, 0xFF, 0xFF, 0x00, 0x05}
	validSRT := []byte("1\n00:00:01,000 --> 00:00:02,500\n中文字幕测试内容\n")

	xunleiProv := &fallbackStubSubtitleProvider{
		name: "xunlei",
		results: []subtitle.Result{
			{
				Provider: "xunlei",
				ID:       "bad-1",
				Title:    "FNS-154 损坏候选",
				Lang:     "zh-Hans",
				Filename: "FNS-154.srt",
				Score:    99,
			},
		},
		payloads: map[string][]byte{
			"bad-1": corruptBytes,
		},
	}
	subcatProv := &fallbackStubSubtitleProvider{
		name: "subtitlecat",
		results: []subtitle.Result{
			{
				Provider: "subtitlecat",
				ID:       "good-2",
				Title:    "FNS-154 正常中字",
				Lang:     "zh-Hans",
				Filename: "FNS-154.zh-Hans.srt",
				Score:    80,
			},
		},
		payloads: map[string][]byte{
			"good-2": validSRT,
		},
	}

	svc := New(database, nil, nil, Options{
		DataDir: dataDir,
		SubtitleRegistry: func(config.AppConfig) *subtitle.Registry {
			reg := subtitle.NewRegistry()
			reg.Register(xunleiProv)
			reg.Register(subcatProv)
			return reg
		},
	})

	root, err := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	missing, err := svc.ListAllMissingSubtitleItems(ctx, root.ID, "jav")
	if err != nil || len(missing) != 1 {
		t.Fatalf("ListAllMissingSubtitleItems = (%d, %v), want 1", len(missing), err)
	}

	res := svc.BackfillMissingSubtitleItem(ctx, missing[0], SubtitleBackfillAllRequest{
		CategoryID: "jav",
	})
	if res.Status != "ok" {
		t.Fatalf("expected fallback to succeed, got status=%q err=%q", res.Status, res.Error)
	}
	if res.Provider != "subtitlecat" {
		t.Fatalf("expected fallback winner provider=subtitlecat, got %q", res.Provider)
	}
	if xunleiProv.downloads.Load() != 1 || subcatProv.downloads.Load() != 1 {
		t.Fatalf("expected 1 attempt on xunlei and 1 on subtitlecat, got (%d, %d)",
			xunleiProv.downloads.Load(), subcatProv.downloads.Load())
	}

	// Verify subtitle file actually exists on disk.
	entries, err := os.ReadDir(workDir)
	if err != nil {
		t.Fatal(err)
	}
	foundSub := false
	for _, e := range entries {
		if strings.HasSuffix(strings.ToLower(e.Name()), ".srt") {
			foundSub = true
			break
		}
	}
	if !foundSub {
		t.Fatalf("expected downloaded fallback .srt in %s", workDir)
	}

	// Verify failure reporting when all candidates are corrupted.
	xunleiOnly := &fallbackStubSubtitleProvider{
		name: "xunlei",
		results: []subtitle.Result{
			{Provider: "xunlei", ID: "b1", Lang: "zh-Hans", Filename: "FNS-154-1.srt", Score: 95},
			{Provider: "xunlei", ID: "b2", Lang: "zh-Hans", Filename: "FNS-154-2.srt", Score: 90},
		},
		payloads: map[string][]byte{
			"b1": corruptBytes,
			"b2": corruptBytes,
		},
	}
	svcFail := New(database, nil, nil, Options{
		DataDir: dataDir,
		SubtitleRegistry: func(config.AppConfig) *subtitle.Registry {
			reg := subtitle.NewRegistry()
			reg.Register(xunleiOnly)
			return reg
		},
	})
	itemNoSub := missing[0]
	itemNoSub.HasSubtitle = false
	failRes := svcFail.BackfillMissingSubtitleItem(ctx, itemNoSub, SubtitleBackfillAllRequest{
		CategoryID:      "jav",
		OverwritePolicy: config.OverwriteReplace,
	})
	if failRes.Status != "failed" || !strings.Contains(failRes.Error, "已尝试 2 条候选均失败") {
		t.Fatalf("expected multi-attempt failure summary, got %+v", failRes)
	}
	if xunleiOnly.downloads.Load() != 2 {
		t.Fatalf("expected 2 attempts on failing candidates, got %d", xunleiOnly.downloads.Load())
	}
}
