package replacement

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func testCfg() config.ReplacementConfig {
	cfg := config.DefaultReplacementConfig()
	cfg.Enabled = true
	cfg.AutoReplace = true
	return cfg
}

func openTempDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatalf("db.Open error = %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("db.Close error = %v", err)
		}
	})
	return database
}

func writeTestFile(t *testing.T, root, rel string, content string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(rel, "/")))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%q): %v", full, err)
	}
	return full
}

func fileExists(root, rel string) bool {
	full := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(rel, "/")))
	st, err := os.Stat(full)
	return err == nil && !st.IsDir()
}

func readTestFile(t *testing.T, root, rel string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(rel, "/")))
	data, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", full, err)
	}
	return string(data)
}

func TestPreview_IdentityVerification(t *testing.T) {
	svc := New(nil, nil, testCfg())
	ctx := context.Background()

	// Canonical equivalence: case, hyphen, zero-padding.
	plan, err := svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "SSIS-001",
			Files:  []VideoFile{{Path: "/lib/SSIS-001/SSIS-001-720p.mp4", Size: 1000, Quality: "720p"}},
		},
		Incoming: Version{
			Number: "ssis1",
			Files:  []VideoFile{{Path: "/inbox/ssis001-1080p.mp4", Size: 2000, Quality: "1080p"}},
		},
	})
	if err != nil {
		t.Fatalf("Preview error = %v", err)
	}
	if plan.Decision != DecisionReplace {
		t.Fatalf("Decision = %q, want %q (reasons: %v)", plan.Decision, DecisionReplace, plan.Reasons)
	}
	if plan.Number != "SSIS-001" {
		t.Fatalf("Number = %q, want SSIS-001", plan.Number)
	}

	// FC2 variants match.
	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "FC2-PPV-1234567",
			Files:  []VideoFile{{Path: "/lib/FC2-1234567/fc2-1234567.mp4", Size: 1000, Quality: "720p"}},
		},
		Incoming: Version{
			Number: "fc2-1234567",
			Files:  []VideoFile{{Path: "/inbox/fc2-ppv-1234567-1080p.mp4", Size: 2000, Quality: "1080p"}},
		},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("FC2 match failed: decision=%v reasons=%v err=%v", plan.Decision, plan.Reasons, err)
	}

	// Number mismatch rejected EVEN with Force=true.
	plan, err = svc.Preview(ctx, PreviewRequest{
		Force: true,
		Existing: Version{
			Number: "SSIS-001",
			Files:  []VideoFile{{Path: "/lib/SSIS-001/SSIS-001.mp4", Size: 1000, Quality: "720p"}},
		},
		Incoming: Version{
			Number: "SSIS-002",
			Files:  []VideoFile{{Path: "/inbox/SSIS-002-4K.mp4", Size: 5000, Quality: "4k"}},
		},
	})
	if err != nil {
		t.Fatalf("Preview error = %v", err)
	}
	if plan.Decision != DecisionReject {
		t.Fatalf("Decision = %q, want %q", plan.Decision, DecisionReject)
	}

	// Product ID mismatch rejected EVEN with Force=true.
	plan, err = svc.Preview(ctx, PreviewRequest{
		Force: true,
		Existing: Version{
			Number:    "SSIS-001",
			ProductID: "ssis00001",
			Files:     []VideoFile{{Path: "/lib/SSIS-001/SSIS-001.mp4", Size: 1000, Quality: "720p"}},
		},
		Incoming: Version{
			Number:    "SSIS-001",
			ProductID: "ssis00002",
			Files:     []VideoFile{{Path: "/inbox/SSIS-001-4K.mp4", Size: 5000, Quality: "4k"}},
		},
	})
	if err != nil || plan.Decision != DecisionReject {
		t.Fatalf("ProductID mismatch should reject: decision=%v err=%v", plan.Decision, err)
	}

	// Cross match: existing Number vs incoming ProductID only.
	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "SSIS-001",
			Files:  []VideoFile{{Path: "/lib/SSIS-001/SSIS-001.mp4", Size: 1000, Quality: "720p"}},
		},
		Incoming: Version{
			ProductID: "ssis00001",
			Files:     []VideoFile{{Path: "/inbox/SSIS-001-4K.mp4", Size: 5000, Quality: "4k"}},
		},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("Cross Number/ProductID match failed: decision=%v reasons=%v err=%v", plan.Decision, plan.Reasons, err)
	}

	// Incoming filename parsed as another number -> reject.
	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "SSIS-001",
			Files:  []VideoFile{{Path: "/lib/SSIS-001/SSIS-001.mp4", Size: 1000, Quality: "720p"}},
		},
		Incoming: Version{
			Number: "SSIS-001",
			Files:  []VideoFile{{Path: "/inbox/ABP-123-4K.mp4", Size: 5000, Quality: "4k"}},
		},
	})
	if err != nil || plan.Decision != DecisionReject {
		t.Fatalf("Filename mismatch should reject: decision=%v err=%v", plan.Decision, err)
	}

	// Identical file path -> reject.
	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "SSIS-001",
			Files:  []VideoFile{{Path: "/lib/SSIS-001/SSIS-001.mp4", Size: 1000, Quality: "720p"}},
		},
		Incoming: Version{
			Number: "SSIS-001",
			Files:  []VideoFile{{Path: "/lib/SSIS-001/SSIS-001.mp4", Size: 1000, Quality: "4k"}},
		},
	})
	if err != nil || plan.Decision != DecisionReject {
		t.Fatalf("Same file path should reject: decision=%v err=%v", plan.Decision, err)
	}
}

func TestPreview_PartsCompleteness(t *testing.T) {
	svc := New(nil, nil, testCfg())
	ctx := context.Background()

	existingMulti := Version{
		Number: "IPX-100",
		Files: []VideoFile{
			{Path: "/lib/IPX-100/IPX-100-CD1.mp4", Size: 1000, Quality: "720p"},
			{Path: "/lib/IPX-100/IPX-100-CD2.mp4", Size: 1000, Quality: "720p"},
		},
	}

	// Incomplete incoming (missing CD2) -> reject (even with Force).
	plan, err := svc.Preview(ctx, PreviewRequest{
		Force:    true,
		Existing: existingMulti,
		Incoming: Version{
			Number: "IPX-100",
			Files:  []VideoFile{{Path: "/inbox/IPX-100-CD1-4K.mp4", Size: 3000, Quality: "4k"}},
		},
	})
	if err != nil || plan.Decision != DecisionReject {
		t.Fatalf("Incomplete parts should reject: decision=%v err=%v", plan.Decision, err)
	}

	// Non-contiguous parts (CD1, CD3) -> reject.
	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: existingMulti,
		Incoming: Version{
			Number: "IPX-100",
			Files: []VideoFile{
				{Path: "/inbox/IPX-100-CD1-4K.mp4", Size: 3000, Quality: "4k"},
				{Path: "/inbox/IPX-100-CD3-4K.mp4", Size: 3000, Quality: "4k"},
			},
		},
	})
	if err != nil || plan.Decision != DecisionReject {
		t.Fatalf("Gapped parts should reject: decision=%v err=%v", plan.Decision, err)
	}

	// Single full file replacing multi-part -> replace.
	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: existingMulti,
		Incoming: Version{
			Number: "IPX-100",
			Files:  []VideoFile{{Path: "/inbox/IPX-100-1080p.mp4", Size: 4000, Quality: "1080p"}},
		},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("Full file should replace multi-part: decision=%v reasons=%v err=%v", plan.Decision, plan.Reasons, err)
	}

	// Complete multi-part incoming -> replace.
	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: existingMulti,
		Incoming: Version{
			Number: "IPX-100",
			Files: []VideoFile{
				{Path: "/inbox/IPX-100-CD1-1080p.mp4", Size: 2500, Quality: "1080p"},
				{Path: "/inbox/IPX-100-CD2-1080p.mp4", Size: 2500, Quality: "1080p"},
			},
		},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("Complete multi-part should replace: decision=%v reasons=%v err=%v", plan.Decision, plan.Reasons, err)
	}
}

func TestPreview_ComparisonAndMultiVersion(t *testing.T) {
	ctx := context.Background()
	cfg := testCfg()
	cfg.PreferSubtitle = true
	cfg.MinSizeGainPct = 20
	svc := New(nil, nil, cfg)

	// Subtitle beats non-sub at equal quality.
	plan, err := svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/lib/ABC-001/ABC-001-1080p.mp4", Size: 2000, Quality: "1080p"}},
		},
		Incoming: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/inbox/ABC-001-1080p-C.mp4", Size: 1800, Quality: "1080p"}},
		},
	})
	if err != nil || plan.Decision != DecisionReplace || !plan.IncomingScore.HasSubtitle {
		t.Fatalf("Subtitle at equal quality should replace: decision=%v score=%+v err=%v", plan.Decision, plan.IncomingScore, err)
	}

	// Lower quality with subtitle does NOT beat higher quality without subtitle.
	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/lib/ABC-001/ABC-001-4K.mp4", Size: 4000, Quality: "4k"}},
		},
		Incoming: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/inbox/ABC-001-1080p-C.mp4", Size: 2000, Quality: "1080p"}},
		},
	})
	if err != nil || plan.Decision != DecisionKeep {
		t.Fatalf("1080p+sub should NOT replace 4K non-sub: decision=%v reasons=%v err=%v", plan.Decision, plan.Reasons, err)
	}

	// Higher quality without subtitle beats lower quality with subtitle (with warning).
	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/lib/ABC-001/ABC-001-720p-C.mp4", Size: 1000, Quality: "720p"}},
		},
		Incoming: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/inbox/ABC-001-4K.mp4", Size: 4000, Quality: "4k"}},
		},
	})
	if err != nil || plan.Decision != DecisionReplace || len(plan.Warnings) == 0 {
		t.Fatalf("4K non-sub should replace 720p+sub with subtitle-loss warning: decision=%v warnings=%v err=%v", plan.Decision, plan.Warnings, err)
	}

	// Existing subtitle keeps against equal-quality non-sub even with bigger size.
	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/lib/ABC-001/ABC-001-1080p.mp4", Size: 2000, Quality: "1080p"}},
			Assets: []string{"/lib/ABC-001/ABC-001.srt"},
		},
		Incoming: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/inbox/ABC-001-1080p.mp4", Size: 4000, Quality: "1080p"}},
		},
	})
	if err != nil || plan.Decision != DecisionKeep {
		t.Fatalf("Existing sub should keep against same quality non-sub: decision=%v err=%v", plan.Decision, err)
	}

	// Same quality +10% size (<20%) -> keep; +25% size (>=20%) -> replace.
	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/lib/ABC-001/ABC-001-1080p.mp4", Size: 1000, Quality: "1080p"}},
		},
		Incoming: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/inbox/ABC-001-1080p-v2.mp4", Size: 1100, Quality: "1080p"}},
		},
	})
	if err != nil || plan.Decision != DecisionKeep {
		t.Fatalf("10%% gain should keep: decision=%v reasons=%v err=%v", plan.Decision, plan.Reasons, err)
	}

	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/lib/ABC-001/ABC-001-1080p.mp4", Size: 1000, Quality: "1080p"}},
		},
		Incoming: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/inbox/ABC-001-1080p-v2.mp4", Size: 1250, Quality: "1080p"}},
		},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("25%% gain should replace: decision=%v reasons=%v err=%v", plan.Decision, plan.Reasons, err)
	}

	// Multi-version existing (720p + 1080p): incoming 1080p with only +5% over 1080p keeps; 4K replaces both!
	existingMultiVer := Version{
		Number: "ABC-001",
		Files: []VideoFile{
			{Path: "/lib/ABC-001/ABC-001-720p.mp4", Size: 1000, Quality: "720p"},
			{Path: "/lib/ABC-001/ABC-001-1080p.mp4", Size: 2000, Quality: "1080p"},
		},
	}
	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: existingMultiVer,
		Incoming: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/inbox/ABC-001-1080p-new.mp4", Size: 2100, Quality: "1080p"}},
		},
	})
	if err != nil || plan.Decision != DecisionKeep {
		t.Fatalf("Multi-version best is 1080p, should keep: decision=%v err=%v", plan.Decision, err)
	}

	plan, err = svc.Preview(ctx, PreviewRequest{
		Existing: existingMultiVer,
		Incoming: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/inbox/ABC-001-4K.mp4", Size: 3000, Quality: "4k"}},
		},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("4K should replace multi-version existing: decision=%v err=%v", plan.Decision, err)
	}
	var recycledCount int
	for _, st := range plan.Steps {
		if st.Action == ActionRecycle {
			recycledCount++
		}
	}
	if recycledCount != 2 {
		t.Fatalf("expected 2 old versions recycled, got %d (%+v)", recycledCount, plan.Steps)
	}
}

func TestPreview_WhitelistAndForce(t *testing.T) {
	ctx := context.Background()
	cfg := testCfg()
	cfg.WhitelistNumbers = []string{"ssis-1"}
	svc := New(nil, nil, cfg)

	req := PreviewRequest{
		Existing: Version{
			Number: "SSIS-001",
			Files:  []VideoFile{{Path: "/lib/SSIS-001/SSIS-001-720p.mp4", Size: 1000, Quality: "720p"}},
		},
		Incoming: Version{
			Number: "SSIS-001",
			Files:  []VideoFile{{Path: "/inbox/SSIS-001-4K.mp4", Size: 5000, Quality: "4k"}},
		},
	}
	plan, err := svc.Preview(ctx, req)
	if err != nil || plan.Decision != DecisionKeep {
		t.Fatalf("Whitelisted number should keep: decision=%v reasons=%v err=%v", plan.Decision, plan.Reasons, err)
	}
	if svc.ShouldAutoExecute(plan) {
		t.Fatalf("ShouldAutoExecute should be false for keep")
	}

	req.Force = true
	plan, err = svc.Preview(ctx, req)
	if err != nil || plan.Decision != DecisionReplace || !plan.Forced {
		t.Fatalf("Force should override whitelist: decision=%v forced=%v err=%v", plan.Decision, plan.Forced, err)
	}
	if svc.ShouldAutoExecute(plan) {
		t.Fatalf("ShouldAutoExecute should be false when Forced=true")
	}
}

func TestPreview_StrmGuard(t *testing.T) {
	ctx := context.Background()
	cfg := testCfg()
	cfg.LinkStrmOriginal = true
	svc := New(nil, nil, cfg)

	baseReq := PreviewRequest{
		Existing: Version{
			Number:   "ABC-001",
			StrmPath: "/strm/ABC-001.strm",
			Files: []VideoFile{
				{Path: "/cloud/ABC-001/ABC-001-720p.mp4", Size: 1000, Quality: "720p"},
				{Path: "/cloud/ABC-001/ABC-001-1080p.mp4", Size: 2000, Quality: "1080p"},
			},
		},
		Incoming: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/inbox/ABC-001-4K.mp4", Size: 4000, Quality: "4k"}},
		},
	}

	// Missing STRM mapping -> reject even with Force.
	missingReq := baseReq
	missingReq.Force = true
	plan, err := svc.Preview(ctx, missingReq)
	if err != nil || plan.Decision != DecisionReject {
		t.Fatalf("Missing STRM mapping should reject: decision=%v err=%v", plan.Decision, err)
	}

	// Mapping points outside Existing.Files -> reject.
	outsideReq := baseReq
	outsideReq.StrmOriginals = map[string]string{"/strm/ABC-001.strm": "/cloud/OTHER/ABC-001.mp4"}
	plan, err = svc.Preview(ctx, outsideReq)
	if err != nil || plan.Decision != DecisionReject {
		t.Fatalf("Unknown STRM target should reject: decision=%v err=%v", plan.Decision, err)
	}

	// Ambiguous mapping (duplicate basename across files when relative) -> reject.
	ambigReq := PreviewRequest{
		Existing: Version{
			Number:   "ABC-001",
			StrmPath: "/strm/ABC-001.strm",
			Files: []VideoFile{
				{Path: "/cloud/v1/ABC-001.mp4", Size: 1000, Quality: "720p"},
				{Path: "/cloud/v2/ABC-001.mp4", Size: 2000, Quality: "1080p"},
			},
		},
		Incoming: Version{
			Number: "ABC-001",
			Files:  []VideoFile{{Path: "/inbox/ABC-001-4K.mp4", Size: 4000, Quality: "4k"}},
		},
		StrmOriginals: map[string]string{"/strm/ABC-001.strm": "ABC-001.mp4"},
	}
	plan, err = svc.Preview(ctx, ambigReq)
	if err != nil || plan.Decision != DecisionReject {
		t.Fatalf("Ambiguous STRM basename should reject: decision=%v err=%v", plan.Decision, err)
	}

	// Unique mapping -> replace with StrmOriginal and warning.
	uniqueReq := baseReq
	uniqueReq.StrmOriginals = map[string]string{"/strm/ABC-001.strm": "/cloud/ABC-001/ABC-001-1080p.mp4"}
	plan, err = svc.Preview(ctx, uniqueReq)
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("Unique STRM mapping should replace: decision=%v reasons=%v err=%v", plan.Decision, plan.Reasons, err)
	}
	if plan.StrmOriginal != "/cloud/ABC-001/ABC-001-1080p.mp4" {
		t.Fatalf("StrmOriginal = %q", plan.StrmOriginal)
	}
	if len(plan.Warnings) == 0 {
		t.Fatalf("expected STRM regeneration warning")
	}
}

func TestExecuteAndRestore_LocalClientAndRealDB(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	client, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	database := openTempDB(t)

	// Setup multi-part existing version + exclusive + shared assets.
	writeTestFile(t, root, "/lib/ABC-001/ABC-001-CD1.mp4", "old-cd1")
	writeTestFile(t, root, "/lib/ABC-001/ABC-001-CD2.mp4", "old-cd2")
	writeTestFile(t, root, "/lib/ABC-001/ABC-001-CD1.srt", "old-sub")
	writeTestFile(t, root, "/lib/ABC-001/old-thumb.jpg", "old-thumb")
	writeTestFile(t, root, "/lib/ABC-001/poster.jpg", "shared-poster")
	writeTestFile(t, root, "/lib/ABC-001/movie.nfo", "shared-nfo")

	// Setup incoming full 4K version + new subtitle (plus references to shared poster/nfo).
	writeTestFile(t, root, "/inbox/ABC-001-4K-C.mp4", "new-4k-video")
	writeTestFile(t, root, "/inbox/ABC-001-4K-C.srt", "new-4k-sub")

	cfg := testCfg()
	cfg.RetentionDays = 15
	svc := New(client, database, cfg)

	prevNow := nowFunc
	fixedNow := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return fixedNow }
	defer func() { nowFunc = prevNow }()

	plan, err := svc.Preview(ctx, PreviewRequest{
		LibraryRoot: "/lib",
		Existing: Version{
			Number: "abc-1",
			Dir:    "/lib/ABC-001",
			Files: []VideoFile{
				{Path: "/lib/ABC-001/ABC-001-CD1.mp4", Size: 1000, Quality: "720p"},
				{Path: "/lib/ABC-001/ABC-001-CD2.mp4", Size: 1000, Quality: "720p"},
			},
			Assets: []string{
				"/lib/ABC-001/ABC-001-CD1.srt",
				"/lib/ABC-001/old-thumb.jpg",
				"/lib/ABC-001/poster.jpg",
				"/lib/ABC-001/movie.nfo",
			},
		},
		Incoming: Version{
			Number: "ABC-001",
			Dir:    "/inbox",
			Files: []VideoFile{
				{Path: "/inbox/ABC-001-4K-C.mp4", Size: 4000, Quality: "4k"},
			},
			Assets: []string{
				"/lib/ABC-001/poster.jpg", // shared asset
				"/lib/ABC-001/movie.nfo",  // shared asset
				"/inbox/ABC-001-4K-C.srt", // new exclusive asset
			},
		},
	})
	if err != nil {
		t.Fatalf("Preview error = %v", err)
	}
	if plan.Decision != DecisionReplace {
		t.Fatalf("Decision = %q, reasons=%v", plan.Decision, plan.Reasons)
	}

	res, err := svc.Execute(ctx, plan, 42)
	if err != nil {
		t.Fatalf("Execute error = %v", err)
	}
	if res.RecordID <= 0 || res.Record == nil {
		t.Fatalf("expected persisted record, got %+v", res)
	}

	wantRecycleDir := "/lib/.kurakeep_recycle/20261216T100000Z_ABC-001"
	if res.RecycleDir != wantRecycleDir {
		t.Fatalf("RecycleDir = %q, want %q", res.RecycleDir, wantRecycleDir)
	}

	// Shared assets must stay in library dir; exclusive old files must be in recycle dir; incoming files must be in library dir.
	for _, p := range []string{
		"/lib/ABC-001/poster.jpg",
		"/lib/ABC-001/movie.nfo",
		"/lib/ABC-001/ABC-001-4K-C.mp4",
		"/lib/ABC-001/ABC-001-4K-C.srt",
		wantRecycleDir + "/ABC-001-CD1.mp4",
		wantRecycleDir + "/ABC-001-CD2.mp4",
		wantRecycleDir + "/ABC-001-CD1.srt",
		wantRecycleDir + "/old-thumb.jpg",
	} {
		if !fileExists(root, p) {
			t.Fatalf("expected file to exist after Execute: %s", p)
		}
	}
	for _, gone := range []string{
		"/lib/ABC-001/ABC-001-CD1.mp4",
		"/lib/ABC-001/ABC-001-CD2.mp4",
		"/lib/ABC-001/ABC-001-CD1.srt",
		"/lib/ABC-001/old-thumb.jpg",
		"/inbox/ABC-001-4K-C.mp4",
		"/inbox/ABC-001-4K-C.srt",
		wantRecycleDir + "/poster.jpg",
		wantRecycleDir + "/movie.nfo",
	} {
		if fileExists(root, gone) {
			t.Fatalf("file should NOT exist at %s after Execute", gone)
		}
	}

	// Verify DB record and JSON manifest.
	recs, err := svc.List(ctx, StatusReplaced, 42, 10)
	if err != nil || len(recs) != 1 {
		t.Fatalf("List error=%v len=%d", err, len(recs))
	}
	var manifest Manifest
	if err := json.Unmarshal([]byte(recs[0].Reason), &manifest); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if len(manifest.KeptAssets) != 2 {
		t.Fatalf("KeptAssets = %v, want 2", manifest.KeptAssets)
	}
	wantExp := fixedNow.Add(15 * 24 * time.Hour).Unix()
	if recs[0].ExpiresAt != wantExp {
		t.Fatalf("ExpiresAt = %d, want %d", recs[0].ExpiresAt, wantExp)
	}

	// Restore back to old version.
	rest, err := svc.Restore(ctx, res.RecordID)
	if err != nil {
		t.Fatalf("Restore error = %v", err)
	}
	if rest.Status != StatusRestored || len(rest.RestoredMoves) != 4 || len(rest.MovedAsideToRecycle) != 2 {
		t.Fatalf("unexpected RestoreResult: %+v", rest)
	}

	for _, p := range []string{
		"/lib/ABC-001/ABC-001-CD1.mp4",
		"/lib/ABC-001/ABC-001-CD2.mp4",
		"/lib/ABC-001/ABC-001-CD1.srt",
		"/lib/ABC-001/old-thumb.jpg",
		"/lib/ABC-001/poster.jpg",
		"/lib/ABC-001/movie.nfo",
		wantRecycleDir + "/restored_aside/ABC-001-4K-C.mp4",
		wantRecycleDir + "/restored_aside/ABC-001-4K-C.srt",
	} {
		if !fileExists(root, p) {
			t.Fatalf("expected file to exist after Restore: %s", p)
		}
	}
	if fileExists(root, "/lib/ABC-001/ABC-001-4K-C.mp4") {
		t.Fatalf("installed 4K video should have been moved aside from library")
	}
	if got := readTestFile(t, root, "/lib/ABC-001/ABC-001-CD1.mp4"); got != "old-cd1" {
		t.Fatalf("restored content = %q", got)
	}

	// Double restore must fail.
	if _, err := svc.Restore(ctx, res.RecordID); err == nil {
		t.Fatalf("expected error on second Restore")
	}
}

func TestExecuteAndRestore_SameFilenameOccupancy(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	client, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	database := openTempDB(t)
	svc := New(client, database, testCfg())

	writeTestFile(t, root, "/lib/SSIS-001/SSIS-001.mp4", "old-720p-bytes")
	writeTestFile(t, root, "/inbox/SSIS-001/SSIS-001.mp4", "new-4k-bytes")

	plan, err := svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "SSIS-001",
			Files:  []VideoFile{{Path: "/lib/SSIS-001/SSIS-001.mp4", Size: 1000, Quality: "720p"}},
		},
		Incoming: Version{
			Number: "SSIS-001",
			Files:  []VideoFile{{Path: "/inbox/SSIS-001/SSIS-001.mp4", Size: 4000, Quality: "4k"}},
		},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("Preview failed: decision=%v err=%v", plan.Decision, err)
	}

	res, err := svc.Execute(ctx, plan, 1)
	if err != nil {
		t.Fatalf("Execute error = %v", err)
	}
	if got := readTestFile(t, root, "/lib/SSIS-001/SSIS-001.mp4"); got != "new-4k-bytes" {
		t.Fatalf("library file after Execute = %q", got)
	}

	if _, err := svc.Restore(ctx, res.RecordID); err != nil {
		t.Fatalf("Restore error = %v", err)
	}
	if got := readTestFile(t, root, "/lib/SSIS-001/SSIS-001.mp4"); got != "old-720p-bytes" {
		t.Fatalf("library file after Restore = %q", got)
	}
	if got := readTestFile(t, root, res.RecycleDir+"/restored_aside/SSIS-001.mp4"); got != "new-4k-bytes" {
		t.Fatalf("aside new file content = %q", got)
	}
}

type failingMoveClient struct {
	storage.Client
	failOnMove int32
	moves      atomic.Int32
	err        error
}

func (c *failingMoveClient) Move(ctx context.Context, id, targetDirID string, pacer *storage.Pacer) error {
	n := c.moves.Add(1)
	if n == c.failOnMove {
		return c.err
	}
	return c.Client.Move(ctx, id, targetDirID, pacer)
}

type failingInsertStore struct {
	Store
}

func (s *failingInsertStore) InsertReplacementRecord(context.Context, *db.ReplacementRecord) error {
	return errors.New("simulated db write failure")
}

func TestExecute_InterruptionRollback(t *testing.T) {
	ctx := context.Background()

	// Case 1: failure on 3rd Move (after 2 old files moved to recycle, during incoming install) rolls everything back.
	t.Run("mid_move_failure", func(t *testing.T) {
		root := t.TempDir()
		local, err := storage.NewLocalClient(root)
		if err != nil {
			t.Fatal(err)
		}
		database := openTempDB(t)
		fc := &failingMoveClient{Client: local, failOnMove: 3, err: context.Canceled}
		svc := New(fc, database, testCfg())

		writeTestFile(t, root, "/lib/ABC-001/ABC-001-CD1.mp4", "cd1")
		writeTestFile(t, root, "/lib/ABC-001/ABC-001-CD2.mp4", "cd2")
		writeTestFile(t, root, "/inbox/ABC-001-4K.mp4", "new4k")

		plan, err := svc.Preview(ctx, PreviewRequest{
			Existing: Version{
				Number: "ABC-001",
				Files: []VideoFile{
					{Path: "/lib/ABC-001/ABC-001-CD1.mp4", Size: 1000, Quality: "720p"},
					{Path: "/lib/ABC-001/ABC-001-CD2.mp4", Size: 1000, Quality: "720p"},
				},
			},
			Incoming: Version{
				Number: "ABC-001",
				Files:  []VideoFile{{Path: "/inbox/ABC-001-4K.mp4", Size: 4000, Quality: "4k"}},
			},
		})
		if err != nil || plan.Decision != DecisionReplace {
			t.Fatalf("Preview failed: %v %+v", err, plan)
		}

		if _, err := svc.Execute(ctx, plan, 7); err == nil {
			t.Fatalf("expected Execute to fail on 3rd move")
		}

		// Both CD1 and CD2 must be restored to /lib/ABC-001/, incoming stays in /inbox/, no DB records created.
		for _, p := range []string{
			"/lib/ABC-001/ABC-001-CD1.mp4",
			"/lib/ABC-001/ABC-001-CD2.mp4",
			"/inbox/ABC-001-4K.mp4",
		} {
			if !fileExists(root, p) {
				t.Fatalf("expected file intact after rollback: %s", p)
			}
		}
		recs, err := svc.List(ctx, "all", 0, 10)
		if err != nil || len(recs) != 0 {
			t.Fatalf("expected 0 DB records after rollback, got %d (err=%v)", len(recs), err)
		}
	})

	// Case 2: DB insert failure rolls back ALL moves (both recycled & installed).
	t.Run("db_failure_rolls_back", func(t *testing.T) {
		root := t.TempDir()
		local, err := storage.NewLocalClient(root)
		if err != nil {
			t.Fatal(err)
		}
		database := openTempDB(t)
		svc := New(local, &failingInsertStore{Store: database}, testCfg())

		writeTestFile(t, root, "/lib/DEF-002/DEF-002.mp4", "old")
		writeTestFile(t, root, "/inbox/DEF-002-4K.mp4", "new")

		plan, err := svc.Preview(ctx, PreviewRequest{
			Existing: Version{
				Number: "DEF-002",
				Files:  []VideoFile{{Path: "/lib/DEF-002/DEF-002.mp4", Size: 1000, Quality: "720p"}},
			},
			Incoming: Version{
				Number: "DEF-002",
				Files:  []VideoFile{{Path: "/inbox/DEF-002-4K.mp4", Size: 4000, Quality: "4k"}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Execute(ctx, plan, 8); err == nil {
			t.Fatalf("expected Execute to fail when DB fails")
		}
		if !fileExists(root, "/lib/DEF-002/DEF-002.mp4") || !fileExists(root, "/inbox/DEF-002-4K.mp4") {
			t.Fatalf("files should be rolled back to original locations")
		}
		if fileExists(root, "/lib/DEF-002/DEF-002-4K.mp4") {
			t.Fatalf("installed file should have been rolled back")
		}
	})
}

// fake115Client simulates an opaque-ID backend (BackendName == "115") where file/dir IDs are numeric strings
// and file IDs remain stable across Move.
type fake115Client struct {
	nextID int
	dirs   map[string]string       // path -> id
	paths  map[string]string       // id -> path
	files  map[string]*fake115File // id -> file
}

type fake115File struct {
	id       string
	name     string
	parentID string
}

func newFake115Client() *fake115Client {
	return &fake115Client{
		nextID: 100,
		dirs:   map[string]string{"/": "0"},
		paths:  map[string]string{"0": "/"},
		files:  map[string]*fake115File{},
	}
}

func (f *fake115Client) mkdirPath(p string) string {
	p = cleanPath(p)
	if id, ok := f.dirs[p]; ok {
		return id
	}
	parent := "/"
	cur := ""
	for _, seg := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		if seg == "" {
			continue
		}
		cur += "/" + seg
		if _, ok := f.dirs[cur]; !ok {
			f.nextID++
			id := strings.ReplaceAll(strings.TrimSpace(time.Unix(0, int64(f.nextID)).Format(".000000000")), ".", "")
			f.dirs[cur] = id
			f.paths[id] = cur
		}
		parent = cur
	}
	return f.dirs[parent]
}

func (f *fake115Client) addFile(dirPath, name, id string) {
	dirID := f.mkdirPath(dirPath)
	f.files[id] = &fake115File{id: id, name: name, parentID: dirID}
}

func (f *fake115Client) BackendName() string                  { return config.Backend115 }
func (f *fake115Client) TestConnection(context.Context) error { return nil }
func (f *fake115Client) ResolveDir(_ context.Context, ref string) (string, error) {
	if ref == "" || ref == "/" || ref == "0" {
		return "0", nil
	}
	if _, ok := f.paths[ref]; ok {
		return ref, nil
	}
	if id, ok := f.dirs[cleanPath(ref)]; ok {
		return id, nil
	}
	return "", errors.New("dir not found: " + ref)
}
func (f *fake115Client) ListDir(_ context.Context, dirID string) ([]storage.Entry, error) {
	id := dirID
	if pID, ok := f.dirs[cleanPath(dirID)]; ok {
		id = pID
	}
	dirPath, ok := f.paths[id]
	if !ok {
		return nil, errors.New("dir not found: " + dirID)
	}
	var out []storage.Entry
	for p, cid := range f.dirs {
		if p != "/" && cleanPath(filepath.ToSlash(filepath.Dir(p))) == dirPath {
			out = append(out, storage.Entry{ID: cid, Name: filepath.Base(p), IsDir: true})
		}
	}
	for _, file := range f.files {
		if file.parentID == id {
			out = append(out, storage.Entry{ID: file.id, Name: file.name, Size: 1000})
		}
	}
	return out, nil
}
func (f *fake115Client) Mkdir(_ context.Context, parentID, name string, _ *storage.Pacer) (string, error) {
	pPath, ok := f.paths[parentID]
	if !ok {
		return "", errors.New("parent not found")
	}
	return f.mkdirPath(joinStoragePath(pPath, name)), nil
}
func (f *fake115Client) Rename(context.Context, string, string, *storage.Pacer) error {
	return errors.New("unexpected rename")
}
func (f *fake115Client) Move(_ context.Context, id, targetDirID string, _ *storage.Pacer) error {
	file, ok := f.files[id]
	if !ok {
		return errors.New("file not found: " + id)
	}
	if _, ok := f.paths[targetDirID]; !ok {
		if resolved, ok2 := f.dirs[cleanPath(targetDirID)]; ok2 {
			targetDirID = resolved
		} else {
			return errors.New("target dir not found: " + targetDirID)
		}
	}
	for _, other := range f.files {
		if other.parentID == targetDirID && strings.EqualFold(other.name, file.name) && other.id != file.id {
			return storage.ErrAlreadyExists
		}
	}
	file.parentID = targetDirID
	return nil
}
func (f *fake115Client) Delete(context.Context, []string, *storage.Pacer, string) error {
	return errors.New("Delete must never be called")
}

func TestExecuteAndRestore_OpaqueIDBackend(t *testing.T) {
	ctx := context.Background()
	c := newFake115Client()
	c.addFile("/lib/SSIS-009", "SSIS-009-720p.mp4", "1001")
	c.addFile("/inbox/SSIS-009", "SSIS-009-4K.mp4", "2002")

	database := openTempDB(t)
	svc := New(c, database, testCfg())

	plan, err := svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "SSIS-009",
			Files:  []VideoFile{{Path: "/lib/SSIS-009/SSIS-009-720p.mp4", FileID: "1001", Size: 1000, Quality: "720p"}},
		},
		Incoming: Version{
			Number: "SSIS-009",
			Files:  []VideoFile{{Path: "/inbox/SSIS-009/SSIS-009-4K.mp4", FileID: "2002", Size: 4000, Quality: "4k"}},
		},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("Preview failed: %v %+v", err, plan)
	}

	res, err := svc.Execute(ctx, plan, 99)
	if err != nil {
		t.Fatalf("Execute error = %v", err)
	}
	if c.files["2002"].parentID != c.dirs["/lib/SSIS-009"] {
		t.Fatalf("incoming file 2002 not moved to library")
	}
	if c.files["1001"].parentID != c.dirs[res.RecycleDir] {
		t.Fatalf("old file 1001 not moved to recycle dir %s", res.RecycleDir)
	}

	if _, err := svc.Restore(ctx, res.RecordID); err != nil {
		t.Fatalf("Restore error = %v", err)
	}
	if c.files["1001"].parentID != c.dirs["/lib/SSIS-009"] {
		t.Fatalf("old file 1001 not restored to library")
	}
	if !slices.Contains([]string{c.dirs[res.RecycleDir+"/restored_aside"]}, c.files["2002"].parentID) {
		t.Fatalf("new file 2002 not moved aside to recycle")
	}
}

func TestExecuteAndRestore_IdentityVerificationRejectsSwaps(t *testing.T) {
	ctx := context.Background()

	// 1. Source swapped/modified after Preview -> Execute aborts with zero moves.
	t.Run("execute_rejects_source_swap", func(t *testing.T) {
		root := t.TempDir()
		client, err := storage.NewLocalClient(root)
		if err != nil {
			t.Fatal(err)
		}
		database := openTempDB(t)
		svc := New(client, database, testCfg())

		writeTestFile(t, root, "/lib/SSIS-001/SSIS-001.mp4", "old-720p-bytes")
		inPath := writeTestFile(t, root, "/inbox/SSIS-001/SSIS-001-4K.mp4", "new-4k-bytes-A")

		plan, err := svc.Preview(ctx, PreviewRequest{
			Existing: Version{
				Number: "SSIS-001",
				Files:  []VideoFile{{Path: "/lib/SSIS-001/SSIS-001.mp4", Quality: "720p"}},
			},
			Incoming: Version{
				Number: "SSIS-001",
				Files:  []VideoFile{{Path: "/inbox/SSIS-001/SSIS-001-4K.mp4", Quality: "4k"}},
			},
		})
		if err != nil || plan.Decision != DecisionReplace {
			t.Fatalf("Preview failed: %v %+v", err, plan)
		}

		// Swap incoming content with exact same byte length (different content) after Preview.
		if err := os.WriteFile(inPath, []byte("new-4k-bytes-B"), 0o644); err != nil {
			t.Fatal(err)
		}

		if _, err := svc.Execute(ctx, plan, 10); err == nil {
			t.Fatalf("expected Execute to reject modified incoming source file")
		}
		// Zero moves: old file and swapped incoming file remain in original places, no recycle dir created.
		if !fileExists(root, "/lib/SSIS-001/SSIS-001.mp4") || !fileExists(root, "/inbox/SSIS-001/SSIS-001-4K.mp4") {
			t.Fatalf("expected zero moves when Execute rejects swapped source")
		}
		if _, err := os.Stat(filepath.Join(root, "lib", ".kurakeep_recycle")); !os.IsNotExist(err) {
			t.Fatalf("expected no recycle dir created when pre-flight verification fails")
		}
	})

	// 2. Installed target swapped with a 3rd file after Execute -> Restore rejects without touching 3rd file or recycle.
	t.Run("restore_rejects_third_file_swap_local", func(t *testing.T) {
		root := t.TempDir()
		client, err := storage.NewLocalClient(root)
		if err != nil {
			t.Fatal(err)
		}
		database := openTempDB(t)
		svc := New(client, database, testCfg())

		writeTestFile(t, root, "/lib/SSIS-002/SSIS-002.mp4", "old-720p-orig")
		writeTestFile(t, root, "/inbox/SSIS-002/SSIS-002-4K.mp4", "new-4k-orig")

		plan, err := svc.Preview(ctx, PreviewRequest{
			Existing: Version{
				Number: "SSIS-002",
				Files:  []VideoFile{{Path: "/lib/SSIS-002/SSIS-002.mp4", Quality: "720p"}},
			},
			Incoming: Version{
				Number: "SSIS-002",
				Files:  []VideoFile{{Path: "/inbox/SSIS-002/SSIS-002-4K.mp4", Quality: "4k"}},
			},
		})
		if err != nil || plan.Decision != DecisionReplace {
			t.Fatalf("Preview failed: %v %+v", err, plan)
		}
		res, err := svc.Execute(ctx, plan, 11)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}

		// Replace installed file in library with a 3rd file of the same filename & byte length.
		thirdPath := filepath.Join(root, "lib", "SSIS-002", "SSIS-002-4K.mp4")
		if err := os.WriteFile(thirdPath, []byte("third-file!"), 0o644); err != nil {
			t.Fatal(err)
		}

		if _, err := svc.Restore(ctx, res.RecordID); err == nil {
			t.Fatalf("expected Restore to reject swapped 3rd file at installed target")
		}
		if got := readTestFile(t, root, "/lib/SSIS-002/SSIS-002-4K.mp4"); got != "third-file!" {
			t.Fatalf("3rd file must remain untouched, got %q", got)
		}
		if fileExists(root, res.RecycleDir+"/restored_aside/SSIS-002-4K.mp4") {
			t.Fatalf("3rd file must NEVER be moved into restored_aside")
		}
		if !fileExists(root, res.RecycleDir+"/SSIS-002.mp4") {
			t.Fatalf("recycled original file must remain safely in recycle bin")
		}
	})

	// 3. Opaque-ID backend: replacing file with same name & new ID must NEVER trigger name-only fallback in Restore.
	t.Run("restore_rejects_opaque_id_name_only_swap", func(t *testing.T) {
		c := newFake115Client()
		c.addFile("/lib/SSIS-010", "SSIS-010-720p.mp4", "1001")
		c.addFile("/inbox/SSIS-010", "SSIS-010-4K.mp4", "2002")

		database := openTempDB(t)
		svc := New(c, database, testCfg())

		plan, err := svc.Preview(ctx, PreviewRequest{
			Existing: Version{
				Number: "SSIS-010",
				Files:  []VideoFile{{Path: "/lib/SSIS-010/SSIS-010-720p.mp4", FileID: "1001", Size: 1000, Quality: "720p"}},
			},
			Incoming: Version{
				Number: "SSIS-010",
				Files:  []VideoFile{{Path: "/inbox/SSIS-010/SSIS-010-4K.mp4", FileID: "2002", Size: 4000, Quality: "4k"}},
			},
		})
		if err != nil || plan.Decision != DecisionReplace {
			t.Fatalf("Preview failed: %v %+v", err, plan)
		}
		res, err := svc.Execute(ctx, plan, 12)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}

		// Delete 2002 and put an unrelated 3rd file 3003 with the exact same name in /lib/SSIS-010.
		delete(c.files, "2002")
		c.addFile("/lib/SSIS-010", "SSIS-010-4K.mp4", "3003")

		if _, err := svc.Restore(ctx, res.RecordID); err == nil {
			t.Fatalf("expected Restore to reject opaque-ID mismatch instead of falling back to name match")
		}
		if c.files["3003"].parentID != c.dirs["/lib/SSIS-010"] {
			t.Fatalf("3rd file 3003 must not be moved out of library")
		}
		if c.files["1001"].parentID != c.dirs[res.RecycleDir] {
			t.Fatalf("recycled 1001 must remain in recycle bin")
		}
	})
}
