package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/library"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestV204_AutoReplaceRequiresStrongVideoAndAssetContentHashes(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1735000000, 0)
	oldTime := now.Add(-2 * time.Hour)

	for _, scenario := range []string{"empty_video_hash_with_size_mtime", "dedup_key_video_hash", "asset_missing_hash", "asset_swapped_on_disk", "lone_cd1_rejected"} {
		t.Run(scenario, func(t *testing.T) {
			inName := "SSIS-001-4K.mp4"
			if scenario == "lone_cd1_rejected" {
				inName = "SSIS-001-CD1-4K.mp4"
			}
			eng, cfg, source := reviewFixture(t, inName, false)
			cfg.Replacement.AutoReplace = true
			if err := eng.db.SaveConfig(ctx, cfg); err != nil {
				t.Fatal(err)
			}
			lc, err := storage.NewLocalClient(cfg.LocalRoot)
			if err != nil {
				t.Fatal(err)
			}
			var sidecars []string
			if scenario == "asset_missing_hash" || scenario == "asset_swapped_on_disk" {
				sidecars = []string{"SSIS-001-720p.srt"}
			}
			mi, files := seedLocalLibraryMovie(
				t, eng.db, cfg.LocalRoot, lc,
				"/library/jav/SSIS-001",
				[]string{"SSIS-001-720p.mp4"},
				"SSIS-001", "720P",
				[][]byte{bytes.Repeat([]byte("7"), 2<<20)},
				oldTime, sidecars,
			)
			switch scenario {
			case "empty_video_hash_with_size_mtime":
				mfs, _ := eng.db.ListMediaFiles(ctx, mi.ID)
				mfs[0].Fingerprint = ""
				if err := eng.db.ReplaceMediaFilesForItem(ctx, mi.ID, mfs); err != nil {
					t.Fatal(err)
				}
			case "dedup_key_video_hash":
				mfs, _ := eng.db.ListMediaFiles(ctx, mi.ID)
				mfs[0].Fingerprint = "jav:ssis-001"
				if err := eng.db.ReplaceMediaFilesForItem(ctx, mi.ID, mfs); err != nil {
					t.Fatal(err)
				}
			case "asset_swapped_on_disk":
				assets, _ := eng.db.ListMediaAssets(ctx, mi.ID)
				subOS := v202OSPath(cfg.LocalRoot, assets[0].LocalPath)
				info, _ := os.Stat(subOS)
				fp, _ := storage.ComputeFileSHA256(ctx, lc, assets[0].LocalPath)
				assets[0].Size = info.Size()
				assets[0].Mtime = info.ModTime().Unix()
				assets[0].Fingerprint = fp
				if err := eng.db.UpsertMediaAsset(ctx, &assets[0]); err != nil {
					t.Fatal(err)
				}
				// Swap exclusive subtitle preserving exact size & mtime.
				orig, _ := os.ReadFile(subOS)
				orig[len(orig)/2] ^= 1
				if err := os.WriteFile(subOS, orig, 0o644); err != nil {
					t.Fatal(err)
				}
				_ = os.Chtimes(subOS, info.ModTime(), info.ModTime())
			}

			rec, err := eng.RunOnce(ctx, nil, "manual")
			if err != nil {
				t.Fatalf("RunOnce err = %v", err)
			}
			if rec.IngestedCount != 0 || rec.ReviewCount != 1 {
				t.Fatalf("expected manual review block for %s, got %+v", scenario, rec)
			}
			if records, err := eng.db.ListReplacementRecords(ctx, "all", 0, 10); err != nil || len(records) != 0 {
				t.Fatalf("expected 0 replacement records for %s, got %+v (%v)", scenario, records, err)
			}
			if _, err := os.Stat(v202OSPath(cfg.LocalRoot, files[0])); err != nil {
				t.Fatalf("existing library file must remain on disk: %v", err)
			}
			if _, err := os.Stat(v202OSPath(cfg.LocalRoot, source.SourceID)); err != nil {
				t.Fatalf("incoming file must remain in inbox: %v", err)
			}
		})
	}
}

type scanDuringMoveClient struct {
	*storage.LocalClient
	onMove func()
}

func (c *scanDuringMoveClient) Move(ctx context.Context, id, dir string, pacer *storage.Pacer) error {
	if err := c.LocalClient.Move(ctx, id, dir, pacer); err != nil {
		return err
	}
	if c.onMove != nil {
		fn := c.onMove
		c.onMove = nil
		fn()
	}
	return nil
}

func TestV204_ConcurrentScanDuringExecuteAndRestorePreservesItemAndAddedSubtitles(t *testing.T) {
	ctx := t.Context()
	eng, cfg, source := reviewFixture(t, "SSIS-001-4K.mp4", false)
	cfg.Replacement.AutoReplace = true
	if err := eng.db.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	const destDir = "/library/jav/SSIS-001"
	const oldVid = destDir + "/SSIS-001-720p.mp4"
	writeReviewSource(t, cfg.LocalRoot, InboxTargetItem{SourceID: oldVid, Size: 1100000, Mtime: source.Mtime})

	lib := library.New(eng.db, nil, nil, library.Options{DataDir: t.TempDir()})
	rootRow, err := lib.AddRoot(ctx, library.RootInput{Backend: cfg.Backend, CategoryID: "jav", RootKind: "library", RootPath: cfg.JavLibrary})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lib.ScanRoot(ctx, rootRow.ID); err != nil {
		t.Fatal(err)
	}
	items, _, err := eng.db.QueryMediaItems(ctx, db.MediaFilter{PageSize: 10})
	if err != nil || len(items) != 1 {
		t.Fatalf("initial items = %+v err=%v", items, err)
	}
	origID := items[0].ID

	lc, err := storage.NewLocalClient(cfg.LocalRoot)
	if err != nil {
		t.Fatal(err)
	}
	client := &scanDuringMoveClient{
		LocalClient: lc,
		onMove: func() {
			if _, serr := lib.ScanRoot(ctx, rootRow.ID); serr != nil {
				t.Errorf("concurrent ScanRoot during Execute: %v", serr)
			}
		},
	}
	eng.storageFactory = func(config.AppConfig) (storage.Client, error) { return client, nil }

	rec, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil || rec.IngestedCount != 1 {
		t.Fatalf("RunOnce = (%+v, %v)", rec, err)
	}
	afterExec, err := eng.db.GetMediaItem(ctx, origID)
	if err != nil || afterExec.ID != origID {
		t.Fatalf("expected original MediaItem %d preserved across concurrent scan during Execute, err=%v", origID, err)
	}

	// Add a subtitle on disk and scan it, then trigger concurrent scan during Restore.
	addedSub := destDir + "/SSIS-001.zh.srt"
	writeReviewSource(t, cfg.LocalRoot, InboxTargetItem{SourceID: addedSub, Size: 20, Mtime: source.Mtime})
	if _, err := lib.ScanRoot(ctx, rootRow.ID); err != nil {
		t.Fatal(err)
	}
	records, err := eng.db.ListReplacementRecords(ctx, "all", 0, 10)
	if err != nil || len(records) != 1 {
		t.Fatalf("records = %+v err=%v", records, err)
	}
	client.onMove = func() {
		if _, serr := lib.ScanRoot(ctx, rootRow.ID); serr != nil {
			t.Errorf("concurrent ScanRoot during Restore: %v", serr)
		}
	}
	rest, err := eng.RestoreReplacement(ctx, records[0].ID)
	if err != nil || !rest.MediaSynced {
		t.Fatalf("RestoreReplacement = (%+v, %v)", rest, err)
	}
	afterRest, err := eng.db.GetMediaItem(ctx, origID)
	if err != nil || afterRest.PrimaryFileID != oldVid {
		t.Fatalf("restored item = %+v err=%v", afterRest, err)
	}
	files, _ := eng.db.ListMediaFiles(ctx, origID)
	if len(files) != 2 {
		t.Fatalf("expected restored video + added subtitle in media_files, got %+v", files)
	}
	if _, err := os.Stat(filepath.Join(cfg.LocalRoot, filepath.FromSlash(addedSub))); err != nil {
		t.Fatalf("added subtitle missing from disk: %v", err)
	}
}
