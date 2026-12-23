package engine

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestV203LegacyRunMigrationCannotTouchAnotherRoot(t *testing.T) {
	ctx := t.Context()
	for _, mode := range []string{config.OrganizeModeCopy, config.OrganizeModeMove} {
		t.Run(mode, func(t *testing.T) {
			env := newV202RollbackEnv(t, mode, nil)
			dir := t.TempDir()
			legacy, err := db.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			actions, err := env.database.ListRunActions(ctx, env.runID)
			if err != nil || len(actions) == 0 {
				t.Fatalf("actions = %v %v", actions, err)
			}
			for i := range actions {
				if err := legacy.InsertRunAction(ctx, &actions[i]); err != nil {
					t.Fatal(err)
				}
			}
			if err := legacy.Close(); err != nil {
				t.Fatal(err)
			}
			raw, err := sql.Open("sqlite", filepath.Join(dir, "kurakeep.db"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := raw.ExecContext(ctx, "ALTER TABLE run_actions DROP COLUMN meta_json"); err != nil {
				t.Fatal(err)
			}
			if err := raw.Close(); err != nil {
				t.Fatal(err)
			}
			upgraded, err := db.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer upgraded.Close()
			cfg := env.cfg
			cfg.LocalRoot = t.TempDir()
			file := v202OSPath(cfg.LocalRoot, v202TargetRel)
			if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("unrelated"), 0644); err != nil {
				t.Fatal(err)
			}
			if err := upgraded.SaveConfig(ctx, cfg); err != nil {
				t.Fatal(err)
			}
			eng := New(upgraded, NewHub(), WithOpDelayOverride(0, 0))
			result, err := eng.RollbackRun(ctx, env.runID)
			if err != nil || result.OK || result.Reverted != 0 || result.Failed != len(actions) {
				t.Fatalf("legacy rollback: %+v %v", result, err)
			}
			if got, err := os.ReadFile(file); err != nil || string(got) != "unrelated" {
				t.Fatalf("unrelated file modified: %q %v", got, err)
			}
		})
	}
}

func TestV203RollbackOnlyRecordedWrites(t *testing.T) {
	ctx := t.Context()
	strm := t.TempDir()
	env := newV202RollbackEnv(t, config.OrganizeModeMove, func(cfg *config.AppConfig) {
		cfg.Cover.LocalStrmRoot = strm
		cfg.Artwork.Mode = config.ArtworkModeLocalStrm
		cfg.Artwork.GenerateNFO = true
	})
	nfo := filepath.Join(strm, "三上悠亚", "SSIS-001 日本語タイトル", "movie.nfo")
	if _, err := os.Stat(nfo); err != nil {
		t.Fatal(err)
	}
	personal := filepath.Join(filepath.Dir(nfo), "personal.txt")
	if err := os.WriteFile(personal, []byte("mine"), 0644); err != nil {
		t.Fatal(err)
	}
	rb, err := env.eng.RollbackRun(ctx, env.runID)
	if err != nil || !rb.OK {
		t.Fatalf("rollback: %+v %v", rb, err)
	}
	if _, err := os.Stat(nfo); !os.IsNotExist(err) {
		t.Fatalf("generated file remained: %v", err)
	}
	if data, err := os.ReadFile(personal); err != nil || string(data) != "mine" {
		t.Fatalf("personal lost: %q %v", data, err)
	}
	// A personal file already present when the actions are saved is never ours.
	target := "/library/jav/abc"
	if err := os.MkdirAll(v202OSPath(env.root, target), 0755); err != nil {
		t.Fatal(err)
	}
	userFile := v202OSPath(env.root, target+"/movie.nfo")
	if err := os.WriteFile(userFile, []byte("user NFO"), 0644); err != nil {
		t.Fatal(err)
	}
	env.eng.recordRunActions(ctx, env.cfg, env.client, 12345, 0, []db.RunAction{{Seq: 1, ActionType: "mkdir", DstID: target}})
	if rb, err := env.eng.RollbackRun(ctx, 12345); err != nil || rb.OK {
		t.Fatalf("expected kept directory: %+v %v", rb, err)
	}
	if data, err := os.ReadFile(userFile); err != nil || string(data) != "user NFO" {
		t.Fatalf("personal NFO lost: %q %v", data, err)
	}
}

func TestV203RollbackRechecksAfterDelay(t *testing.T) {
	env := newV202RollbackEnv(t, config.OrganizeModeCopy, nil)
	ctx := t.Context()
	file := v202OSPath(env.root, v202TargetRel)
	want, ok := captureFileIdentity(ctx, env.client, v202TargetRel)
	if !ok {
		t.Fatal("identity missing")
	}
	swapped := false
	pacer := &storage.Pacer{OnOp: func(_, _ int, _ string, _ bool) {
		if swapped {
			return
		}
		swapped = true
		if err := os.WriteFile(file, []byte("replacement"), 0644); err != nil {
			t.Fatal(err)
		}
	}}
	if err := rollbackDeleteFile(ctx, env.client, v202TargetRel, &want, pacer, "copy"); err == nil {
		t.Fatal("expected refusal")
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "replacement" {
		t.Fatalf("swapped file lost: %q %v", data, err)
	}
}

func TestV203CopySwappedBeforeActionRecording(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	client, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"inbox", "library"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(root, "inbox", "video.mp4")
	if err := os.WriteFile(source, []byte("original"), 0644); err != nil {
		t.Fatal(err)
	}
	files, err := client.ListDir(ctx, "/inbox")
	if err != nil || len(files) != 1 {
		t.Fatalf("list: %v %v", files, err)
	}
	cfg := config.DefaultConfig()
	cfg.Backend, cfg.LocalRoot, cfg.JavInbox, cfg.JavLibrary = config.BackendLocal, root, "/inbox", "/library"
	database := newTestDB(t)
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	eng := New(database, NewHub(), WithOpDelayOverride(0, 0))
	plan := &resourcePlan{OrganizeMode: config.OrganizeModeCopy, RelDir: "work", TargetDir: "/library/work", Moves: []fileMovePlan{{Source: files[0], TargetName: "video.mp4"}}}
	const runID = 876
	result, err := eng.executeStoragePlan(ctx, cfg, client, nil, files[0], "/library", plan, runID, nil)
	if err != nil {
		t.Fatal(err)
	}
	copyPath := v202OSPath(root, result.PrimaryFileID)
	info, err := os.Stat(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copyPath, []byte("personal"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(copyPath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	eng.recordRunActions(ctx, cfg, client, runID, 0, result.Actions)
	rb, err := eng.RollbackRun(ctx, runID)
	if err != nil || rb.OK {
		t.Fatalf("expected conflict: %+v %v", rb, err)
	}
	if got, err := os.ReadFile(copyPath); err != nil || string(got) != "personal" {
		t.Fatalf("user file lost: %q %v", got, err)
	}
}

func TestV203ReplacementChecksIndexedIdentityBeforePreview(t *testing.T) {
	for _, scenario := range []string{"middle", "size", "unbound", "other_root"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			env := newV202RollbackEnv(t, config.OrganizeModeMove, func(cfg *config.AppConfig) {
				cfg.Engine.DuplicateIntercept = false
				cfg.Replacement.Enabled = true
				cfg.Replacement.AutoReplace = true
			})
			items, _, err := env.database.QueryMediaItems(ctx, db.MediaFilter{PageSize: 10})
			if err != nil || len(items) != 1 {
				t.Fatalf("initial items = %v %v", items, err)
			}
			old := v202OSPath(env.root, v202TargetRel)
			info, err := os.Stat(old)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(old)
			if err != nil {
				t.Fatal(err)
			}
			root := env.root
			switch scenario {
			case "middle":
				data[len(data)/2] ^= 1
			case "size":
				data = bytes.Repeat([]byte("x"), 50)
			case "unbound":
				if err := env.database.DeleteMediaItem(ctx, items[0].ID); err != nil {
					t.Fatal(err)
				}
				legacy := &db.MediaItem{CategoryID: "jav", Number: "SSIS-001", TargetDir: items[0].TargetDir, QualityTier: "720P"}
				if err := env.database.UpsertMediaItem(ctx, legacy); err != nil {
					t.Fatal(err)
				}
				if err := env.database.UpsertMediaFile(ctx, &db.MediaFile{MediaItemID: legacy.ID, Kind: "video", FileName: "SSIS-001.mp4", FilePath: v202TargetRel, Size: info.Size()}); err != nil {
					t.Fatal(err)
				}
			case "other_root":
				root = t.TempDir()
				env.client, err = storage.NewLocalClient(root)
				if err != nil {
					t.Fatal(err)
				}
				env.cfg.LocalRoot = root
				if err := env.database.SaveConfig(ctx, env.cfg); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Join(root, "library", "jav"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(old, data, 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(old, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			inDir := filepath.Join(root, "inbox", "jav", "SSIS-001-4K")
			if err := os.MkdirAll(inDir, 0755); err != nil {
				t.Fatal(err)
			}
			in := filepath.Join(inDir, "SSIS-001.4k.mp4")
			if err := os.WriteFile(in, bytes.Repeat([]byte("4"), 3<<20), 0644); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{in, inDir} {
				if err := os.Chtimes(name, info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
			}
			rec, err := env.eng.RunOnce(ctx, nil, "manual")
			if err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(old); err != nil || !bytes.Equal(got, data) {
				t.Fatalf("existing file changed: %v", err)
			}
			if scenario == "other_root" {
				after, _, err := env.database.QueryMediaItems(ctx, db.MediaFilter{PageSize: 10})
				if err != nil || rec.IngestedCount != 1 || len(after) != 2 || after[0].StorageScope == after[1].StorageScope || after[0].FileSize == after[1].FileSize {
					t.Fatalf("scope collision: %+v %+v %v", rec, after, err)
				}
			} else {
				if rec.IngestedCount != 0 || rec.ReviewCount != 1 {
					t.Fatalf("unexpected result: %+v", rec)
				}
				if _, err := os.Stat(in); err != nil {
					t.Fatal(err)
				}
			}
			if records, err := env.database.ListReplacementRecords(ctx, "all", 0, 10); err != nil || len(records) != 0 {
				t.Fatalf("unexpected replacement: %+v %v", records, err)
			}
		})
	}
}

func TestV203ReplacementAliasesBeyondFirstPage(t *testing.T) {
	ctx := context.Background()
	database := newTestDB(t)
	eng := New(database, NewHub())
	const scope = "cd2:test:1234"
	for i := 0; i < 502; i++ {
		number := fmt.Sprintf("ABC-%d", i)
		if i == 0 {
			number = "SSIS001"
		}
		if i == 501 {
			number = "SSIS-001"
		}
		item := &db.MediaItem{CategoryID: "jav", Number: number, TargetDir: "/Movies/" + number, StorageScope: scope, IngestedAt: time.Now().Unix() + int64(i)}
		if err := database.UpsertMediaItem(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	item, multi, err := eng.findMatchingMediaItemForReplacement(ctx, &resourcePlan{Number: "ssis-001", MediaType: "jav"}, scope, "/Movies")
	if err != nil || !multi || item != nil {
		t.Fatalf("expected both aliases: %+v %t %v", item, multi, err)
	}
}
