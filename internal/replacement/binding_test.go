package replacement

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestV203ReplacementBoundToOriginalStoreItemAndRecycleRoot(t *testing.T) {
	ctx := t.Context()
	rootA, rootB := t.TempDir(), t.TempDir()
	a, err := storage.NewLocalClient(rootA)
	if err != nil {
		t.Fatal(err)
	}
	b, err := storage.NewLocalClient(rootB)
	if err != nil {
		t.Fatal(err)
	}
	database := openTempDB(t)
	cfg := testCfg()
	svcA, svcB := New(a, database, cfg), New(b, database, cfg)
	const oldPath = "/lib/ABC-203/old.mp4"
	const newPath = "/incoming/4k.mp4"
	const installed = "/lib/ABC-203/4k.mp4"
	mtime := time.Unix(1735000000, 0)
	for _, root := range []string{rootA, rootB} {
		for file, content := range map[string]string{oldPath: "original", newPath: "updated content"} {
			name := writeTestFile(t, root, file, content)
			if err := os.Chtimes(name, mtime, mtime); err != nil {
				t.Fatal(err)
			}
		}
	}
	plan, err := svcA.Preview(ctx, PreviewRequest{
		Existing: Version{Number: "ABC-203", Files: []VideoFile{{Path: oldPath, Quality: "720p"}}},
		Incoming: Version{Number: "ABC-203", Files: []VideoFile{{Path: newPath, Quality: "4K"}}},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("preview: %+v %v", plan, err)
	}
	if _, err := svcB.Execute(ctx, plan, 0); err == nil {
		t.Fatal("cross-root execution allowed")
	}
	if _, err := svcA.Execute(ctx, plan, 42); err == nil {
		t.Fatal("changed item allowed")
	}
	cfg.RecycleDir = "/other_bin"
	if _, err := New(a, database, cfg).Execute(ctx, plan, 0); err == nil {
		t.Fatal("changed recycle path allowed")
	}
	if !fileExists(rootB, oldPath) || !fileExists(rootB, newPath) {
		t.Fatal("changed files on B")
	}
	result, err := svcA.Execute(ctx, plan, 0)
	if err != nil {
		t.Fatal(err)
	}
	// B now has byte- and mtime-identical installed and recycled files.
	for _, m := range result.Moves {
		to := filepath.Join(rootB, filepath.FromSlash(m.DestPath))
		if err := os.MkdirAll(filepath.Dir(to), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(rootB, filepath.FromSlash(m.OrigPath)), to); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svcB.Restore(ctx, result.RecordID); err == nil {
		t.Fatal("cross-root restore allowed")
	}
	if _, err := New(a, database, cfg).Restore(ctx, result.RecordID); err == nil {
		t.Fatal("restore after recycle path change allowed")
	}
	if fileExists(rootB, oldPath) || !fileExists(rootB, installed) {
		t.Fatal("modified B during refused restore")
	}
	if _, err := svcA.Restore(ctx, result.RecordID); err != nil {
		t.Fatal(err)
	}
}

func TestV203ReplacementSyncsExclusiveAssets(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	c, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	database := openTempDB(t)
	svc := New(c, database, testCfg())
	item := &db.MediaItem{StorageScope: c.StorageInstanceID(), CategoryID: "jav", Number: "ABC-203", TargetDir: "/lib/ABC-203"}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	const oldPath = "/lib/ABC-203/old.mp4"
	const newPath = "/incoming/4k.mp4"
	writeTestFile(t, root, oldPath, "original")
	writeTestFile(t, root, newPath, "updated content")
	if err := database.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: item.ID, FileName: "old.mp4", Kind: "video", FilePath: oldPath, StorageFileID: oldPath, Size: 8}); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for kind, name := range map[string]string{"nfo": "movie.nfo", "poster": "poster.jpg", "subtitle": "ABC-203.srt"} {
		file := item.TargetDir + "/" + name
		writeTestFile(t, root, file, "old "+kind)
		paths = append(paths, file)
		if err := database.UpsertMediaAsset(ctx, &db.MediaAsset{MediaItemID: item.ID, Kind: kind, AssetKey: name, LocalPath: file, CloudFileID: file, Status: "present"}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(afterExecute bool) {
		t.Helper()
		assets, err := database.ListMediaAssets(ctx, item.ID)
		if err != nil || len(assets) != 3 {
			t.Fatalf("assets: %+v %v", assets, err)
		}
		for _, asset := range assets {
			if asset.Kind == "subtitle" {
				wantStatus := "present"
				if afterExecute {
					wantStatus = "missing"
				}
				if asset.Status != wantStatus || fileExists(root, asset.LocalPath) != (!afterExecute) {
					t.Fatalf("stale exclusive subtitle asset: %+v (want %s)", asset, wantStatus)
				}
				if !afterExecute && (asset.CloudFileID != asset.LocalPath || !storage.IsContentHash(asset.Fingerprint)) {
					t.Fatalf("missing restored subtitle identity: %+v", asset)
				}
				continue
			}
			// Compatible movie.nfo and poster.jpg remain present and untouched in library across video upgrade!
			if asset.Status != "present" || !fileExists(root, asset.LocalPath) {
				t.Fatalf("compatible asset must remain present in library: %+v", asset)
			}
		}
	}
	plan, err := svc.Preview(ctx, PreviewRequest{MediaItemID: item.ID,
		Existing: Version{Number: item.Number, Files: []VideoFile{{Path: oldPath, Quality: "720p"}}, Assets: paths},
		Incoming: Version{Number: item.Number, Files: []VideoFile{{Path: newPath, Quality: "4k"}}},
	})
	if err != nil || plan.Decision != DecisionReplace {
		t.Fatalf("preview: %+v %v", plan, err)
	}
	result, err := svc.Execute(ctx, plan, item.ID)
	if err != nil || !result.MediaSynced {
		t.Fatalf("execute: %+v %v", result, err)
	}
	check(true)
	restored, err := svc.Restore(ctx, result.RecordID)
	if err != nil || !restored.MediaSynced {
		t.Fatalf("restore: %+v %v", restored, err)
	}
	check(false)
}
