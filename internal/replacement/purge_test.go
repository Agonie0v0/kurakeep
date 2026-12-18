package replacement

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestPurgeExpired_DeletesExpiredAndMarksPurged(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	client, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	database := openTempDB(t)

	// Guard library files & sibling non-recycle folders.
	writeTestFile(t, root, "/lib/ABC-001/ABC-001-720p.mp4", "old-720p")
	writeTestFile(t, root, "/inbox/ABC-001-4K.mp4", "new-4k")

	writeTestFile(t, root, "/lib/DEF-002/DEF-002-720p.mp4", "old-def-720p")
	writeTestFile(t, root, "/inbox/DEF-002-4K.mp4", "new-def-4k")

	cfg := testCfg()
	cfg.RetentionDays = 1
	svc := New(client, database, cfg)

	prevNow := nowFunc
	baseNow := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return baseNow }
	t.Cleanup(func() { nowFunc = prevNow })

	execWork := func(num, oldPath, inPath string) *Result {
		plan, pErr := svc.Preview(ctx, PreviewRequest{
			LibraryRoot: "/lib",
			Existing: Version{
				Number: num,
				Dir:    "/lib/" + num,
				Files:  []VideoFile{{Path: oldPath, Quality: "720p"}},
			},
			Incoming: Version{
				Number: num,
				Dir:    "/inbox",
				Files:  []VideoFile{{Path: inPath, Size: 4000, Quality: "4k"}},
			},
		})
		if pErr != nil || plan.Decision != DecisionReplace {
			t.Fatalf("Preview(%s) = (%+v, %v)", num, plan, pErr)
		}
		res, eErr := svc.Execute(ctx, plan, 0)
		if eErr != nil {
			t.Fatalf("Execute(%s) error = %v", num, eErr)
		}
		return res
	}

	resExpired := execWork("ABC-001", "/lib/ABC-001/ABC-001-720p.mp4", "/inbox/ABC-001-4K.mp4")

	// Advance clock by 20h for second record -> expires later (44h after baseNow vs 24h for ABC-001).
	nowFunc = func() time.Time { return baseNow.Add(20 * time.Hour) }
	resActive := execWork("DEF-002", "/lib/DEF-002/DEF-002-720p.mp4", "/inbox/DEF-002-4K.mp4")

	// Seed a wrong-scope record and a tampered-manifest record whose TargetDir must NEVER be deleted!
	wrongScopeManifest, _ := json.Marshal(Manifest{
		Version:      2,
		StorageScope: "cd2:other-host:19798",
		RecycleRoot:  "/lib/.kurakeep_recycle",
		RecycleDir:   "/lib/.kurakeep_recycle/foreign",
		TargetDir:    "/lib/FOREIGN",
	})
	if err := database.InsertReplacementRecord(ctx, (ManifestRecordBuilder{}).build(baseNow.Add(2*time.Hour).Unix(), "/lib/.kurakeep_recycle/foreign", string(wrongScopeManifest))); err != nil {
		t.Fatalf("insert wrong-scope record: %v", err)
	}

	writeTestFile(t, root, "/lib/PROTECTED/keep.mp4", "must-survive")
	tamperedManifest, _ := json.Marshal(Manifest{
		Version:      2,
		StorageScope: client.StorageInstanceID(),
		RecycleRoot:  "/lib/.kurakeep_recycle",
		RecycleDir:   "/lib/PROTECTED",
		TargetDir:    "/lib/PROTECTED",
	})
	tamperedRec := (&ManifestRecordBuilder{Number: "TMP-999"}).build(baseNow.Add(2*time.Hour).Unix(), "/lib/PROTECTED", string(tamperedManifest))
	if err := database.InsertReplacementRecord(ctx, tamperedRec); err != nil {
		t.Fatalf("insert tampered record: %v", err)
	}

	// Move clock to baseNow + 25h: ABC-001 expired (expiresAt = +24h), DEF-002 not yet expired (expiresAt = +44h).
	nowFunc = func() time.Time { return baseNow.Add(25 * time.Hour) }
	purgeRes, err := svc.PurgeExpired(ctx, 50)
	if err != nil {
		t.Fatalf("PurgeExpired error = %v", err)
	}
	if purgeRes.Purged != 1 || purgeRes.Skipped != 1 || len(purgeRes.Errors) != 1 {
		t.Fatalf("unexpected PurgeResult = %+v", purgeRes)
	}

	if _, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(resExpired.RecycleDir))); !os.IsNotExist(statErr) {
		t.Fatalf("expected expired recycle dir %s removed, got err=%v", resExpired.RecycleDir, statErr)
	}
	if _, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(resActive.RecycleDir))); statErr != nil {
		t.Fatalf("expected non-expired recycle dir kept, got err=%v", statErr)
	}
	if !fileExists(root, "/lib/PROTECTED/keep.mp4") {
		t.Fatalf("tampered recycle path deletion leaked into /lib/PROTECTED!")
	}
	if _, statErr := os.Stat(filepath.Join(root, "lib", ".kurakeep_recycle")); statErr != nil {
		t.Fatalf("expected recycle root directory preserved, got %v", statErr)
	}

	gotExpired, err := database.GetReplacementRecord(ctx, resExpired.RecordID)
	if err != nil || gotExpired.Status != "purged" {
		t.Fatalf("expected expired status='purged', got %+v err=%v", gotExpired, err)
	}
	gotActive, err := database.GetReplacementRecord(ctx, resActive.RecordID)
	if err != nil || gotActive.Status != StatusReplaced {
		t.Fatalf("expected non-expired status=%q, got %+v err=%v", StatusReplaced, gotActive, err)
	}
}

type ManifestRecordBuilder struct {
	Number string
}

func (b ManifestRecordBuilder) build(expiresAt int64, recyclePath, reason string) *db.ReplacementRecord {
	num := b.Number
	if num == "" {
		num = "OTH-001"
	}
	return &db.ReplacementRecord{
		MediaItemID: 0,
		Number:      num,
		OldPath:     "/lib/" + num + "/old.mp4",
		OldSize:     100,
		OldQuality:  "720p",
		NewPath:     "/lib/" + num + "/new.mp4",
		NewSize:     200,
		NewQuality:  "4k",
		RecyclePath: recyclePath,
		Reason:      reason,
		Status:      StatusReplaced,
		ExpiresAt:   expiresAt,
	}
}

func TestPurgeExpired_CursorSkipsManyWrongScopeRecords(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	client, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	database := openTempDB(t)

	writeTestFile(t, root, "/lib/SSIS-555/SSIS-555-720p.mp4", "old-720p")
	writeTestFile(t, root, "/inbox/SSIS-555-4K.mp4", "new-4k")

	cfg := testCfg()
	cfg.RetentionDays = 1
	svc := New(client, database, cfg)

	prevNow := nowFunc
	baseNow := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return baseNow }
	t.Cleanup(func() { nowFunc = prevNow })

	// Create 1 valid expired record (ExpiresAt = baseNow + 24h).
	plan, pErr := svc.Preview(ctx, PreviewRequest{
		LibraryRoot: "/lib",
		Existing: Version{
			Number: "SSIS-555",
			Dir:    "/lib/SSIS-555",
			Files:  []VideoFile{{Path: "/lib/SSIS-555/SSIS-555-720p.mp4", Quality: "720p"}},
		},
		Incoming: Version{
			Number: "SSIS-555",
			Dir:    "/inbox",
			Files:  []VideoFile{{Path: "/inbox/SSIS-555-4K.mp4", Size: 4000, Quality: "4k"}},
		},
	})
	if pErr != nil || plan.Decision != DecisionReplace {
		t.Fatalf("Preview failed: (%+v, %v)", plan, pErr)
	}
	res, eErr := svc.Execute(ctx, plan, 0)
	if eErr != nil {
		t.Fatalf("Execute error = %v", eErr)
	}

	// Seed 55 expired wrong-scope records with earlier ExpiresAt timestamps so they precede res in cursor order.
	wrongManifest, _ := json.Marshal(Manifest{
		Version:      2,
		StorageScope: "cd2:other-host:19798",
		RecycleRoot:  "/lib/.kurakeep_recycle",
		RecycleDir:   "/lib/.kurakeep_recycle/foreign",
		TargetDir:    "/lib/FOREIGN",
	})
	for i := 0; i < 55; i++ {
		rec := (&ManifestRecordBuilder{Number: "WRG-001"}).build(
			baseNow.Add(time.Duration(i)*time.Second).Unix(),
			"/lib/.kurakeep_recycle/foreign",
			string(wrongManifest),
		)
		if err := database.InsertReplacementRecord(ctx, rec); err != nil {
			t.Fatalf("insert wrong-scope record %d: %v", i, err)
		}
	}

	nowFunc = func() time.Time { return baseNow.Add(25 * time.Hour) }
	purgeRes, err := svc.PurgeExpired(ctx, 10)
	if err != nil {
		t.Fatalf("PurgeExpired error = %v", err)
	}
	if purgeRes.Purged != 1 {
		t.Fatalf("expected cursor pagination to reach and purge 1 active record after >50 wrong-scope rows, got %+v", purgeRes)
	}
	if _, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(res.RecycleDir))); !os.IsNotExist(statErr) {
		t.Fatalf("expected active expired recycle dir removed, got err=%v", statErr)
	}
	got, err := database.GetReplacementRecord(ctx, res.RecordID)
	if err != nil || got.Status != "purged" {
		t.Fatalf("expected record status='purged', got %+v err=%v", got, err)
	}
}

func TestRestore_AsideCollisionRecordsActualSuffixedPath(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	client, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatalf("NewLocalClient: %v", err)
	}
	database := openTempDB(t)
	svc := New(client, database, testCfg())

	writeTestFile(t, root, "/lib/SSIS-077/SSIS-077.mp4", "old-720p-bytes")
	writeTestFile(t, root, "/inbox/SSIS-077/SSIS-077.mp4", "new-4k-bytes")

	plan, err := svc.Preview(ctx, PreviewRequest{
		Existing: Version{
			Number: "SSIS-077",
			Files:  []VideoFile{{Path: "/lib/SSIS-077/SSIS-077.mp4", Size: int64(len("old-720p-bytes")), Quality: "720p"}},
		},
		Incoming: Version{
			Number: "SSIS-077",
			Files:  []VideoFile{{Path: "/inbox/SSIS-077/SSIS-077.mp4", Size: 4000, Quality: "4k"}},
		},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("Preview failed: decision=%v err=%v", plan.Decision, err)
	}
	res, err := svc.Execute(ctx, plan, 0)
	if err != nil {
		t.Fatalf("Execute error = %v", err)
	}

	// Pre-create restored_aside collision before Restore so Restore must create restored_aside_1.
	writeTestFile(t, root, res.RecycleDir+"/restored_aside/SSIS-077.mp4", "existing-collision")

	rest, err := svc.Restore(ctx, res.RecordID)
	if err != nil {
		t.Fatalf("Restore error = %v", err)
	}
	if len(rest.MovedAsideToRecycle) != 1 {
		t.Fatalf("expected 1 MovedAsideToRecycle entry, got %+v", rest.MovedAsideToRecycle)
	}
	aside := rest.MovedAsideToRecycle[0]
	if !strings.Contains(aside.DestDir, "restored_aside_1") || !strings.Contains(aside.DestPath, "restored_aside_1") {
		t.Fatalf("expected suffixed restored_aside_1 recorded in MoveEntry, got %+v", aside)
	}
	if !fileExists(root, aside.DestPath) {
		t.Fatalf("expected moved-aside file on disk at %q", aside.DestPath)
	}
	if got := readTestFile(t, root, aside.DestPath); got != "new-4k-bytes" {
		t.Fatalf("unexpected moved-aside file contents = %q", got)
	}
	if got := readTestFile(t, root, res.RecycleDir+"/restored_aside/SSIS-077.mp4"); got != "existing-collision" {
		t.Fatalf("pre-existing collision file was overwritten: %q", got)
	}
}
