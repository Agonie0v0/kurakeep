package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func seedDuplicateHistory(t *testing.T, database *db.DB, client storage.Client, h *db.HistoryItem) {
	t.Helper()
	ctx := t.Context()
	cfg, err := database.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.StorageScope = storage.InstanceID(cfg, client)
	if err := database.InsertHistory(ctx, h); err != nil {
		t.Fatal(err)
	}
	eng := New(database, NewHub())
	eng.recordRunActions(ctx, cfg, client, h.RunID, h.ID, []db.RunAction{{Seq: 1, ActionType: "move", DstID: h.PrimaryFileID}})
}

func TestV203DuplicateCleanupPartialDeleteKeepsPrimaryForRetry(t *testing.T) {
	ctx := t.Context()
	ms := newMockStorage(config.BackendCD2)
	database := newTestDB(t)
	cfg := saveEngineTestConfig(t, database, ms, nil)
	eng := New(database, NewHub())
	var versions []duplicateVersion
	for i, dir := range []string{"/library/jav/keep", "/library/jav/delete"} {
		ms.ensurePath(dir)
		h := &db.HistoryItem{RunID: int64(i + 1), Action: "ingested", MediaType: "jav", JavNumber: "ABP-100", TargetDir: dir, TargetDirID: dir, FileSize: 8}
		h.PrimaryFileID = ms.addFile(dir, "CD1.mp4", 8, 100)
		h.KeptFiles = []string{"CD1.mp4", "CD2.mp4"}
		other := ms.addFile(dir, "CD2.mp4", 8, 100)
		seedDuplicateHistory(t, database, ms, h)
		eng.recordRunActions(ctx, cfg, ms, h.RunID, h.ID, []db.RunAction{{Seq: 2, ActionType: "move", DstID: other}})
		version, err := eng.planDuplicateVersion(ctx, ms, h.StorageScope, h)
		if err != nil {
			t.Fatal(err)
		}
		versions = append(versions, version)
	}
	keep, remove := versions[:1], versions[1]
	scope := remove.item.StorageScope
	if err := eng.deleteDuplicateVersion(ctx, ms, &storage.Pacer{MaxOps: 1}, scope, remove, keep); err == nil {
		t.Fatal("expected operation limit")
	}
	h, err := database.GetHistory(ctx, remove.item.ID)
	if err != nil || h.Action != "ingested" || len(h.KeptFiles) != 1 || h.KeptFiles[0] != "CD1.mp4" {
		t.Fatalf("history on partial failure: %+v %v", h, err)
	}
	id, err := database.MediaItemIDForHistory(ctx, h.ID, scope)
	if err != nil {
		t.Fatal(err)
	}
	files, err := database.ListMediaFiles(ctx, id)
	if err != nil || len(files) != 1 || files[0].StorageFileID != h.PrimaryFileID {
		t.Fatalf("index on partial failure: %+v %v", files, err)
	}
	retry, err := eng.planDuplicateVersion(ctx, ms, scope, h)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.deleteDuplicateVersion(ctx, ms, nil, scope, retry, keep); err != nil {
		t.Fatal(err)
	}
	if ms.exists(h.PrimaryFileID) || !ms.exists(keep[0].item.PrimaryFileID) {
		t.Fatal("incorrect files after retry")
	}
}

func TestV203DuplicateCleanupPreservesUnownedFiles(t *testing.T) {
	for _, scenario := range []string{"personal", "other_root", "same_size_swap", "missing_kept", "legacy"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			database := newTestDB(t)
			cfg := config.DefaultConfig()
			cfg.Backend = config.BackendLocal
			cfg.LocalRoot = root
			cfg.JavLibrary = "/lib"
			if err := database.SaveConfig(ctx, cfg); err != nil {
				t.Fatal(err)
			}
			lc, err := storage.NewLocalClient(root)
			if err != nil {
				t.Fatal(err)
			}
			var keep int64
			for i, name := range []string{"keep", "duplicate"} {
				dir := "/lib/" + name
				if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
					t.Fatal(err)
				}
				id := dir + "/movie.mp4"
				if err := os.WriteFile(filepath.Join(root, id), []byte("original"), 0644); err != nil {
					t.Fatal(err)
				}
				h := &db.HistoryItem{RunID: int64(i + 1), Ts: 100, MediaType: "jav", Action: "ingested", JavNumber: "ABP-100", TargetDir: dir, TargetDirID: dir, PrimaryFileID: id, KeptFiles: []string{"movie.mp4"}, FileSize: 8, Fingerprint: "jav:ABP-100"}
				if scenario == "legacy" && i == 1 {
					if err := database.InsertHistory(ctx, h); err != nil {
						t.Fatal(err)
					}
				} else {
					seedDuplicateHistory(t, database, lc, h)
				}
				if i == 0 {
					keep = h.ID
				}
			}
			if scenario == "other_root" {
				root = t.TempDir()
				if err := os.CopyFS(root, os.DirFS(cfg.LocalRoot)); err != nil {
					t.Fatal(err)
				}
				cfg.LocalRoot = root
				if err := database.SaveConfig(ctx, cfg); err != nil {
					t.Fatal(err)
				}
			}
			dir := filepath.Join(root, "lib", "duplicate")
			target := filepath.Join(dir, "movie.mp4")
			if scenario == "same_size_swap" {
				st, err := os.Stat(target)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte("replaced"), 0644); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(target, st.ModTime(), st.ModTime()); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "missing_kept" {
				if err := os.Remove(filepath.Join(root, "lib", "keep", "movie.mp4")); err != nil {
					t.Fatal(err)
				}
			}
			personal := filepath.Join(dir, "personal.txt")
			if err := os.WriteFile(personal, []byte("mine"), 0644); err != nil {
				t.Fatal(err)
			}
			eng := New(database, NewHub(), WithOpDelayOverride(0, 0))
			if n, err := eng.ScanDuplicates(ctx); err != nil || n != 1 {
				t.Fatalf("scan: %d %v", n, err)
			}
			groups, err := eng.ListDuplicateGroups(ctx, "pending")
			if err != nil || len(groups) != 1 {
				t.Fatalf("groups: %+v %v", groups, err)
			}
			n, warnings, err := eng.ResolveDuplicateGroup(ctx, groups[0].ID, "keep_selected", []int64{keep})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(personal); err != nil || string(got) != "mine" {
				t.Fatalf("personal lost: %q %v", got, err)
			}
			_, err = os.Stat(target)
			if scenario == "personal" {
				if n != 1 || len(warnings) != 0 || !os.IsNotExist(err) {
					t.Fatalf("cleanup %d %v stat %v", n, warnings, err)
				}
			} else if n != 0 || len(warnings) == 0 || err != nil {
				t.Fatalf("unsafe cleanup %d %v stat %v", n, warnings, err)
			}
		})
	}
}
