package engine

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestSandboxAndPlanKeepResolutionAndCustomSuffixes(t *testing.T) {
	database, err := db.Open(t.TempDir())
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = t.TempDir()
	cfg.MixedInbox = "/inbox/mixed"
	cfg.JavLibrary = "/library/jav"
	cfg.CnLibrary = "/library/cn"
	cfg.Jav.DirTemplate = "{actor}/{number}"
	cfg.Jav.FileTemplate = "{number}{suffix}{part}"
	cfg.Jav.KeepResolutionSuffix = true
	cfg.Jav.CustomSuffixTokens = []string{"LTX", "HDR"}
	cfg.Normalize()
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	eng := New(database, NewHub(), WithOpDelayOverride(0, 0))
	results, err := eng.TestSandbox(context.Background(), []string{"sone-666-C-4K-LTX.mp4"}, "mixed", false)
	if err != nil {
		t.Fatalf("TestSandbox: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 sandbox result, got %d", len(results))
	}
	got := results[0]
	if got.Number != "SONE-666" {
		t.Fatalf("Number = %q, want SONE-666", got.Number)
	}
	if got.Suffix != "-C-4K-LTX" {
		t.Fatalf("Suffix = %q, want -C-4K-LTX", got.Suffix)
	}
	if got.ResolutionTag != "4K" {
		t.Fatalf("ResolutionTag = %q, want 4K", got.ResolutionTag)
	}
	if !slices.Equal(got.CustomSuffixes, []string{"LTX"}) {
		t.Fatalf("CustomSuffixes = %v, want [LTX]", got.CustomSuffixes)
	}
	if got.TargetFile != "SONE-666-C-4K-LTX.mp4" {
		t.Fatalf("TargetFile = %q, want SONE-666-C-4K-LTX.mp4", got.TargetFile)
	}

	// Verify {resolution} template variable does not duplicate -4K from {suffix}.
	cfg.Jav.FileTemplate = "{number}-{resolution}{suffix}{part}"
	cfg.Normalize()
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig template: %v", err)
	}
	results2, err := eng.TestSandbox(context.Background(), []string{"sone-666-C-4K-LTX.mp4"}, "mixed", false)
	if err != nil {
		t.Fatalf("TestSandbox template: %v", err)
	}
	if results2[0].TargetFile != "SONE-666-4K-C-LTX.mp4" {
		t.Fatalf("TargetFile with {resolution} = %q, want SONE-666-4K-C-LTX.mp4", results2[0].TargetFile)
	}
}

func TestBuildResourcePlanPreservesExplicitOverrideResolutionAndLTX(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.JavLibrary = "/library/jav"
	cfg.Jav.DirTemplate = "{actor}/{number}"
	cfg.Jav.FileTemplate = "{number}{suffix}{part}"
	cfg.Jav.KeepResolutionSuffix = false
	cfg.Jav.CustomSuffixTokens = nil
	cfg.Normalize()

	entry := storage.Entry{ID: "/inbox/raw/sone-666.mp4", Name: "sone-666.mp4", Size: 200 << 20}
	mv := &metadata.Movie{
		Number: "SONE-666",
		Title:  "测试影片",
		Actors: []string{"演员A"},
	}

	plan, err := buildResourcePlan(
		context.Background(),
		entry,
		[]storage.Entry{entry},
		"jav",
		cfg,
		nil,
		nil,
		planOptions{
			OverrideType:   "jav",
			OverrideNumber: "sone-666-C-4K-LTX",
			ExistingMovie:  mv,
			LiveScrape:     false,
		},
	)
	if err != nil {
		t.Fatalf("buildResourcePlan: %v", err)
	}
	if plan.Number != "SONE-666" {
		t.Fatalf("plan.Number = %q, want SONE-666", plan.Number)
	}
	if plan.Suffix != "-C-4K-LTX" {
		t.Fatalf("plan.Suffix = %q, want -C-4K-LTX", plan.Suffix)
	}
	if len(plan.Moves) != 1 || plan.Moves[0].TargetName != "SONE-666-C-4K-LTX.mp4" {
		t.Fatalf("unexpected plan moves: %+v", plan.Moves)
	}
	if !strings.HasSuffix(plan.TargetDir, "/演员A/SONE-666") {
		t.Fatalf("unexpected plan.TargetDir = %q", plan.TargetDir)
	}
}
