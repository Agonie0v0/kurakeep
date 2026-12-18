package replacement

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestV204_PreStoredAssetIdentityBlocksSwappedAndWeakAssets(t *testing.T) {
	ctx := t.Context()

	t.Run("swapped_exclusive_asset_rejected_at_preview", func(t *testing.T) {
		root := t.TempDir()
		c, err := storage.NewLocalClient(root)
		if err != nil {
			t.Fatal(err)
		}
		d := openTempDB(t)
		svc := New(c, d, testCfg())

		const oldVid = "/lib/V204-011/V204-011-720p.mp4"
		const newVid = "/inbox/V204-011-4K.mp4"
		const oldSubPath = "/lib/V204-011/V204-011-720p.srt"
		stamp := time.Unix(1735000000, 0)

		writeTestFile(t, root, oldVid, "old-720p-video")
		writeTestFile(t, root, newVid, "new-4k-video")
		subOS := writeTestFile(t, root, oldSubPath, "1\n00:00:01,000 --> 00:00:02,000\norig")
		_ = os.Chtimes(subOS, stamp, stamp)
		subInfo, _ := os.Stat(subOS)
		vidFP, _ := storage.ComputeFileSHA256(ctx, c, oldVid)
		subFP, _ := storage.ComputeFileSHA256(ctx, c, oldSubPath)

		item := &db.MediaItem{
			StorageScope:  c.StorageInstanceID(),
			CategoryID:    "jav",
			Number:        "V204-011",
			TargetDir:     "/lib/V204-011",
			PrimaryFileID: oldVid,
			QualityTier:   "720p",
			FileSize:      int64(len("old-720p-video")),
		}
		if err := d.UpsertMediaItem(ctx, item); err != nil {
			t.Fatal(err)
		}
		if err := d.UpsertMediaFile(ctx, &db.MediaFile{
			MediaItemID: item.ID, Kind: "video", FileName: "V204-011-720p.mp4",
			FilePath: oldVid, StorageFileID: oldVid, Size: int64(len("old-720p-video")), Fingerprint: vidFP,
		}); err != nil {
			t.Fatal(err)
		}
		if err := d.UpsertMediaAsset(ctx, &db.MediaAsset{
			MediaItemID: item.ID, Kind: "subtitle", AssetKey: "V204-011-720p.srt", LocalPath: oldSubPath,
			CloudFileID: oldSubPath, Size: subInfo.Size(), Mtime: subInfo.ModTime().Unix(),
			Fingerprint: subFP, Status: "present",
		}); err != nil {
			t.Fatal(err)
		}

		// Swap exclusive subtitle on disk preserving exact byte length and mtime.
		if err := os.WriteFile(subOS, []byte("1\n00:00:01,000 --> 00:00:02,000\nswap"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(subOS, stamp, stamp); err != nil {
			t.Fatal(err)
		}

		plan, err := svc.Preview(ctx, PreviewRequest{
			MediaItemID: item.ID,
			Existing: Version{
				Number: item.Number,
				Files:  []VideoFile{{Path: oldVid, Quality: "720p", Fingerprint: vidFP}},
				Assets: []string{oldSubPath},
				AssetMeta: map[string]AssetIdentity{
					oldSubPath: {ID: oldSubPath, Size: subInfo.Size(), Mtime: subInfo.ModTime().Unix(), Fingerprint: subFP},
				},
			},
			Incoming: Version{
				Number: item.Number,
				Files:  []VideoFile{{Path: newVid, Quality: "4K"}},
			},
		})
		if err != nil {
			t.Fatalf("Preview error = %v", err)
		}
		if plan.Decision != DecisionReject {
			t.Fatalf("expected DecisionReject for swapped asset, got %q (reasons=%v)", plan.Decision, plan.Reasons)
		}
	})

	t.Run("missing_db_hash_on_exclusive_asset_blocks_auto_execute", func(t *testing.T) {
		root := t.TempDir()
		c, err := storage.NewLocalClient(root)
		if err != nil {
			t.Fatal(err)
		}
		d := openTempDB(t)
		svc := New(c, d, testCfg())

		const oldVid = "/lib/V204-012/V204-012-720p.mp4"
		const newVid = "/inbox/V204-012-4K.mp4"
		const subPath = "/lib/V204-012/V204-012-720p.srt"

		writeTestFile(t, root, oldVid, "old-720p-video")
		writeTestFile(t, root, newVid, "new-4k-video")
		sOS := writeTestFile(t, root, subPath, "subtitle-bytes")
		sInfo, _ := os.Stat(sOS)
		vidFP, _ := storage.ComputeFileSHA256(ctx, c, oldVid)

		item := &db.MediaItem{
			StorageScope:  c.StorageInstanceID(),
			CategoryID:    "jav",
			Number:        "V204-012",
			TargetDir:     "/lib/V204-012",
			PrimaryFileID: oldVid,
			QualityTier:   "720p",
			FileSize:      int64(len("old-720p-video")),
		}
		if err := d.UpsertMediaItem(ctx, item); err != nil {
			t.Fatal(err)
		}
		if err := d.UpsertMediaFile(ctx, &db.MediaFile{
			MediaItemID: item.ID, Kind: "video", FileName: "V204-012-720p.mp4",
			FilePath: oldVid, StorageFileID: oldVid, Size: int64(len("old-720p-video")), Fingerprint: vidFP,
		}); err != nil {
			t.Fatal(err)
		}
		if err := d.UpsertMediaAsset(ctx, &db.MediaAsset{
			MediaItemID: item.ID, Kind: "subtitle", AssetKey: "V204-012-720p.srt", LocalPath: subPath,
			CloudFileID: subPath, Size: sInfo.Size(), Mtime: sInfo.ModTime().Unix(),
			Fingerprint: "", Status: "present",
		}); err != nil {
			t.Fatal(err)
		}

		plan, err := svc.Preview(ctx, PreviewRequest{
			MediaItemID: item.ID,
			Existing: Version{
				Number: item.Number,
				Files:  []VideoFile{{Path: oldVid, Quality: "720p", Fingerprint: vidFP}},
				Assets: []string{subPath},
			},
			Incoming: Version{
				Number: item.Number,
				Files:  []VideoFile{{Path: newVid, Quality: "4K"}},
			},
		})
		if err != nil || plan.Decision != DecisionReplace {
			t.Fatalf("Preview = (%+v, %v)", plan, err)
		}
		if plan.IdentityConfidence == IdentityContentHash {
			t.Fatalf("expected non-content-hash confidence when indexed asset lacks sha256, got %q", plan.IdentityConfidence)
		}
		if ok, _ := svc.CanAutoExecute(plan); ok {
			t.Fatalf("CanAutoExecute must return false when exclusive asset lacks pre-stored sha256")
		}
		plan.RequireContentIdentity = true
		if _, err := svc.Execute(ctx, plan, item.ID); !errors.Is(err, ErrNoContentIdentity) {
			t.Fatalf("Execute with RequireContentIdentity expected ErrNoContentIdentity, got %v", err)
		}
		if !fileExists(root, oldVid) || !fileExists(root, subPath) {
			t.Fatalf("files must remain untouched after ErrNoContentIdentity")
		}
	})

	t.Run("shared_asset_changed_does_not_block_video_replacement", func(t *testing.T) {
		root := t.TempDir()
		c, err := storage.NewLocalClient(root)
		if err != nil {
			t.Fatal(err)
		}
		d := openTempDB(t)
		svc := New(c, d, testCfg())

		const oldVid = "/lib/shared/V204-013-720p.mp4"
		const newVid = "/inbox/V204-013-4K.mp4"
		const sharedPoster = "/lib/shared/poster.jpg"

		writeTestFile(t, root, oldVid, "old-720p-video")
		writeTestFile(t, root, newVid, "new-4k-video")
		writeTestFile(t, root, sharedPoster, "changed-by-sibling")
		vidFP, _ := storage.ComputeFileSHA256(ctx, c, oldVid)

		itemA := &db.MediaItem{
			StorageScope: c.StorageInstanceID(), CategoryID: "jav", Number: "V204-013",
			TargetDir: "/lib/shared", PrimaryFileID: oldVid, QualityTier: "720p",
		}
		itemB := &db.MediaItem{
			StorageScope: c.StorageInstanceID(), CategoryID: "jav", Number: "V204-014",
			TargetDir: "/lib/shared",
		}
		if err := d.UpsertMediaItem(ctx, itemA); err != nil {
			t.Fatal(err)
		}
		if err := d.UpsertMediaItem(ctx, itemB); err != nil {
			t.Fatal(err)
		}
		if err := d.UpsertMediaFile(ctx, &db.MediaFile{
			MediaItemID: itemA.ID, Kind: "video", FileName: "V204-013-720p.mp4",
			FilePath: oldVid, StorageFileID: oldVid, Size: int64(len("old-720p-video")), Fingerprint: vidFP,
		}); err != nil {
			t.Fatal(err)
		}
		if err := d.UpsertMediaAsset(ctx, &db.MediaAsset{
			MediaItemID: itemB.ID, Kind: "poster", AssetKey: "poster", LocalPath: sharedPoster, Status: "present",
		}); err != nil {
			t.Fatal(err)
		}

		plan, err := svc.Preview(ctx, PreviewRequest{
			MediaItemID: itemA.ID,
			Existing: Version{
				Number: itemA.Number,
				Files:  []VideoFile{{Path: oldVid, Quality: "720p", Fingerprint: vidFP}},
				Assets: []string{sharedPoster},
				AssetMeta: map[string]AssetIdentity{
					sharedPoster: {ID: sharedPoster, Fingerprint: "sha256:0000000000000000000000000000000000000000000000000000000000000000"},
				},
			},
			Incoming: Version{
				Number: itemA.Number,
				Files:  []VideoFile{{Path: newVid, Quality: "4K"}},
			},
		})
		if err != nil || plan.Decision != DecisionReplace {
			t.Fatalf("shared ActionKeep asset should not reject replacement: plan=%+v err=%v", plan, err)
		}
	})
}

func TestV204_CheckPartsRejectsLonePartAndAllowsCompleteVersions(t *testing.T) {
	svc := New(nil, nil, testCfg())
	ctx := t.Context()

	existingFull := Version{
		Number: "SSIS-204",
		Files:  []VideoFile{{Path: "/lib/SSIS-204/SSIS-204-720p.mp4", Size: 1000, Quality: "720p"}},
	}

	for _, lone := range []string{"/inbox/SSIS-204-CD1-4K.mp4", "/inbox/SSIS-204-CD2-4K.mp4"} {
		plan, err := svc.Preview(ctx, PreviewRequest{
			Force:    true,
			Existing: existingFull,
			Incoming: Version{Number: "SSIS-204", Files: []VideoFile{{Path: lone, Size: 5000, Quality: "4K"}}},
		})
		if err != nil || plan.Decision != DecisionReject {
			t.Fatalf("lone part %s should be rejected even with Force=true: decision=%v err=%v", lone, plan.Decision, err)
		}
	}

	// Complete multi-part CD1+CD2 replaces full file cleanly.
	plan, err := svc.Preview(ctx, PreviewRequest{
		Existing: existingFull,
		Incoming: Version{
			Number: "SSIS-204",
			Files: []VideoFile{
				{Path: "/inbox/SSIS-204-CD1-4K.mp4", Size: 2000, Quality: "4K"},
				{Path: "/inbox/SSIS-204-CD2-4K.mp4", Size: 2000, Quality: "4K"},
			},
		},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("complete CD1+CD2 should replace full file: decision=%v reasons=%v err=%v", plan.Decision, plan.Reasons, err)
	}
}

type leaseSpyStore struct {
	*db.DB
	mu           sync.Mutex
	itemAcquires int
	dirAcquires  int
}

func (s *leaseSpyStore) AcquireMediaItemLease(itemID int64) func() {
	s.mu.Lock()
	s.itemAcquires++
	s.mu.Unlock()
	return s.DB.AcquireMediaItemLease(itemID)
}

func (s *leaseSpyStore) AcquireMediaDirLease(scope, dir string) func() {
	s.mu.Lock()
	s.dirAcquires++
	s.mu.Unlock()
	return s.DB.AcquireMediaDirLease(scope, dir)
}

type leaseCheckClient struct {
	*storage.LocalClient
	onMove func()
}

func (c *leaseCheckClient) Move(ctx context.Context, id, dir string, pacer *storage.Pacer) error {
	if c.onMove != nil {
		c.onMove()
	}
	return c.LocalClient.Move(ctx, id, dir, pacer)
}

func TestV204_ExecuteAndRestoreAcquireMediaLeasesAndReportNotFoundSyncError(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	d := openTempDB(t)
	spy := &leaseSpyStore{DB: d}

	const oldVid = "/lib/V204-014/V204-014-720p.mp4"
	const newVid = "/inbox/V204-014-4K.mp4"
	writeTestFile(t, root, oldVid, "old-720p")
	writeTestFile(t, root, newVid, "new-4k")
	oldFP, _ := storage.ComputeFileSHA256(ctx, lc, oldVid)

	item := &db.MediaItem{
		StorageScope:  lc.StorageInstanceID(),
		CategoryID:    "jav",
		Number:        "V204-014",
		TargetDir:     "/lib/V204-014",
		PrimaryFileID: oldVid,
		QualityTier:   "720p",
		FileSize:      int64(len("old-720p")),
	}
	if err := d.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMediaFile(ctx, &db.MediaFile{
		MediaItemID: item.ID, Kind: "video", FileName: "V204-014-720p.mp4",
		FilePath: oldVid, StorageFileID: oldVid, Size: int64(len("old-720p")), Fingerprint: oldFP,
	}); err != nil {
		t.Fatal(err)
	}

	var lockedDuringMove bool
	client := &leaseCheckClient{
		LocalClient: lc,
		onMove: func() {
			if d.IsMediaItemLocked(item.ID) && d.IsMediaDirLocked(lc.StorageInstanceID(), "/lib/V204-014") {
				lockedDuringMove = true
			}
		},
	}
	svc := New(client, spy, testCfg())
	plan, err := svc.Preview(ctx, PreviewRequest{
		MediaItemID: item.ID,
		Existing:    Version{Number: item.Number, Files: []VideoFile{{Path: oldVid, Quality: "720p", Fingerprint: oldFP}}},
		Incoming:    Version{Number: item.Number, Files: []VideoFile{{Path: newVid, Quality: "4K"}}},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("Preview = (%+v, %v)", plan, err)
	}

	res, err := svc.Execute(ctx, plan, item.ID)
	if err != nil || !res.MediaSynced {
		t.Fatalf("Execute = (%+v, %v)", res, err)
	}
	if !lockedDuringMove || spy.itemAcquires == 0 || spy.dirAcquires == 0 {
		t.Fatalf("expected item/dir lease held during Execute move: locked=%v itemAcq=%d dirAcq=%d", lockedDuringMove, spy.itemAcquires, spy.dirAcquires)
	}
	if d.IsMediaItemLocked(item.ID) || d.IsMediaDirLocked(lc.StorageInstanceID(), "/lib/V204-014") {
		t.Fatalf("leases must be released after Execute returns")
	}

	lockedDuringMove = false
	rest, err := svc.Restore(ctx, res.RecordID)
	if err != nil || !rest.MediaSynced {
		t.Fatalf("Restore = (%+v, %v)", rest, err)
	}
	if !lockedDuringMove || spy.itemAcquires < 2 || spy.dirAcquires < 2 {
		t.Fatalf("expected item/dir lease held during Restore move: locked=%v itemAcq=%d dirAcq=%d", lockedDuringMove, spy.itemAcquires, spy.dirAcquires)
	}
	if d.IsMediaItemLocked(item.ID) || d.IsMediaDirLocked(lc.StorageInstanceID(), "/lib/V204-014") {
		t.Fatalf("leases must be released after Restore returns")
	}

	// Verify syncMediaAfterExecute and syncMediaAfterRestore never return (false, nil) on ErrNoRows.
	if err := d.DeleteMediaItem(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	synced, syncErr := svc.syncMediaAfterExecute(ctx, item.ID, plan, nil, nil, nil, "")
	if synced || !errors.Is(syncErr, sql.ErrNoRows) || strings.TrimSpace(syncErr.Error()) == "" {
		t.Fatalf("syncMediaAfterExecute on missing item = (%v, %v), want (false, non-empty error wrapping sql.ErrNoRows)", synced, syncErr)
	}
	rec := &db.ReplacementRecord{ID: res.RecordID, MediaItemID: item.ID, OldQuality: "720p"}
	manifest := &Manifest{TargetDir: "/lib/V204-014"}
	synced, syncErr = svc.syncMediaAfterRestore(ctx, rec, manifest, nil, nil)
	if synced || !errors.Is(syncErr, sql.ErrNoRows) || strings.TrimSpace(syncErr.Error()) == "" {
		t.Fatalf("syncMediaAfterRestore on missing item = (%v, %v), want (false, non-empty error wrapping sql.ErrNoRows)", synced, syncErr)
	}
}

func TestV204_SameDirIncomingAssetsAndRestorePreservesUntouchedSubtitles(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	c, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	d := openTempDB(t)
	svc := New(c, d, testCfg())

	const destDir = "/lib/V204-023"
	const oldVid = destDir + "/V204-023-720p.mp4"
	const newVid = "/inbox/V204-023-4K.mp4"
	const sameDirPoster = destDir + "/poster.jpg"
	const addedSub = destDir + "/V204-023.en.srt"

	writeTestFile(t, root, oldVid, "old-720p")
	writeTestFile(t, root, newVid, "new-4k")
	writeTestFile(t, root, sameDirPoster, "poster-bytes")
	oldFP, _ := storage.ComputeFileSHA256(ctx, c, oldVid)

	item := &db.MediaItem{
		StorageScope:  c.StorageInstanceID(),
		CategoryID:    "jav",
		Number:        "V204-023",
		TargetDir:     destDir,
		PrimaryFileID: oldVid,
		QualityTier:   "720p",
		FileSize:      int64(len("old-720p")),
	}
	if err := d.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMediaFile(ctx, &db.MediaFile{
		MediaItemID: item.ID, Kind: "video", FileName: filepath.Base(oldVid),
		FilePath: oldVid, StorageFileID: oldVid, Size: int64(len("old-720p")), Fingerprint: oldFP,
	}); err != nil {
		t.Fatal(err)
	}

	plan, err := svc.Preview(ctx, PreviewRequest{
		MediaItemID: item.ID,
		Existing:    Version{Number: item.Number, Files: []VideoFile{{Path: oldVid, Quality: "720p", Fingerprint: oldFP}}},
		Incoming: Version{
			Number: item.Number,
			Files:  []VideoFile{{Path: newVid, Quality: "4K"}},
			Assets: []string{sameDirPoster},
		},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("Preview = (%+v, %v)", plan, err)
	}
	res, err := svc.Execute(ctx, plan, item.ID)
	if err != nil || !res.MediaSynced {
		t.Fatalf("Execute = (%+v, %v)", res, err)
	}
	assets, err := d.ListMediaAssets(ctx, item.ID)
	if err != nil || len(assets) != 1 || assets[0].Kind != "poster" || assets[0].Status != "present" || assets[0].LocalPath != sameDirPoster {
		t.Fatalf("expected same-dir incoming poster indexed as present, got %+v (err=%v)", assets, err)
	}

	// Add an untouched subtitle in targetDir after Execute, then Restore.
	writeTestFile(t, root, addedSub, "1\n00:00:01,000 --> 00:00:02,000\nhello\n")
	if err := d.UpsertMediaFile(ctx, &db.MediaFile{
		MediaItemID: item.ID, Kind: "subtitle", FileName: filepath.Base(addedSub),
		FilePath: addedSub, StorageFileID: addedSub, Size: 42, Mtime: time.Now().Unix(),
	}); err != nil {
		t.Fatal(err)
	}

	rest, err := svc.Restore(ctx, res.RecordID)
	if err != nil || !rest.MediaSynced {
		t.Fatalf("Restore = (%+v, %v)", rest, err)
	}
	files, _ := d.ListMediaFiles(ctx, item.ID)
	if len(files) != 2 {
		t.Fatalf("expected restored video + preserved subtitle in media_files, got %+v", files)
	}
	assetsAfter, _ := d.ListMediaAssets(ctx, item.ID)
	foundSub := false
	for _, a := range assetsAfter {
		if a.Kind == "subtitle" && a.Status == "present" && a.LocalPath == addedSub {
			foundSub = true
		}
	}
	if !foundSub {
		t.Fatalf("expected preserved subtitle in media_assets after restore, got %+v", assetsAfter)
	}
	afterItem, _ := d.GetMediaItem(ctx, item.ID)
	if !afterItem.HasSubtitle {
		t.Fatalf("expected HasSubtitle=true when untouched subtitle remains on disk")
	}
}

func TestV204_SameDirIncomingVideoVerifiedBeforeRecycle(t *testing.T) {
	ctx := t.Context()
	for _, mode := range []string{"vanished", "same_size_mtime_mutated"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			c, err := storage.NewLocalClient(root)
			if err != nil {
				t.Fatal(err)
			}
			d := openTempDB(t)
			svc := New(c, d, testCfg())

			const dir = "/lib/V204-012B"
			const oldVid = dir + "/V204-012B-720p.mp4"
			const newVid = dir + "/V204-012B-4K.mp4"
			stamp := time.Unix(1735000000, 0)

			writeTestFile(t, root, oldVid, "old-720p-bytes")
			newOS := writeTestFile(t, root, newVid, "new-4k-expected")
			_ = os.Chtimes(newOS, stamp, stamp)
			oldFP, _ := storage.ComputeFileSHA256(ctx, c, oldVid)

			item := &db.MediaItem{
				StorageScope:  c.StorageInstanceID(),
				CategoryID:    "jav",
				Number:        "V204-012B",
				TargetDir:     dir,
				PrimaryFileID: oldVid,
				QualityTier:   "720p",
				FileSize:      int64(len("old-720p-bytes")),
			}
			if err := d.UpsertMediaItem(ctx, item); err != nil {
				t.Fatal(err)
			}
			if err := d.UpsertMediaFile(ctx, &db.MediaFile{
				MediaItemID: item.ID, Kind: "video", FileName: filepath.Base(oldVid),
				FilePath: oldVid, StorageFileID: oldVid, Size: int64(len("old-720p-bytes")), Fingerprint: oldFP,
			}); err != nil {
				t.Fatal(err)
			}

			plan, err := svc.Preview(ctx, PreviewRequest{
				MediaItemID: item.ID,
				Existing:    Version{Number: item.Number, Files: []VideoFile{{Path: oldVid, Quality: "720p", Fingerprint: oldFP}}},
				Incoming:    Version{Number: item.Number, Files: []VideoFile{{Path: newVid, Quality: "4K"}}},
			})
			if err != nil || plan.Decision != DecisionReplace || plan.IdentityConfidence != IdentityContentHash {
				t.Fatalf("Preview = (%+v, %v)", plan, err)
			}

			if mode == "vanished" {
				if err := os.Remove(newOS); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(newOS, []byte("new-4k-tampered"), 0o644); err != nil {
					t.Fatal(err)
				}
				_ = os.Chtimes(newOS, stamp, stamp)
			}

			if _, err := svc.Execute(ctx, plan, item.ID); err == nil {
				t.Fatalf("expected Execute error for %s same-dir incoming video", mode)
			}
			if !fileExists(root, oldVid) {
				t.Fatalf("old video must not be recycled when same-dir incoming %s", mode)
			}
			after, _ := d.GetMediaItem(ctx, item.ID)
			if after.PrimaryFileID != oldVid {
				t.Fatalf("DB primary file changed unexpectedly: %+v", after)
			}
		})
	}
}

