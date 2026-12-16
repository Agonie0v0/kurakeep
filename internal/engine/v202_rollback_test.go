package engine

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// v202RollbackEnv is a real LocalClient + real DB JAV ingest fixture for run rollback tests.
type v202RollbackEnv struct {
	root     string
	srcFile  string
	database *db.DB
	eng      *Engine
	cfg      config.AppConfig
	client   storage.Client
	runID    int64
}

const v202TargetRel = "/library/jav/三上悠亚/SSIS-001 日本語タイトル/SSIS-001.mp4"

func v202OSPath(root, rel string) string {
	return filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(rel, "/")))
}

func newV202RollbackEnv(t *testing.T, mode string, mutate func(*config.AppConfig)) *v202RollbackEnv {
	t.Helper()
	ctx := context.Background()
	now := time.Unix(1735000000, 0)
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	root := t.TempDir()
	srcDir := filepath.Join(root, "inbox", "jav", "SSIS-001")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "library", "jav"), 0o755); err != nil {
		t.Fatal(err)
	}
	srcFile := filepath.Join(srcDir, "raw.mp4")
	payload := bytes.Repeat([]byte("kurakeep-v202-rollback-"), (2<<20)/23+1)
	if err := os.WriteFile(srcFile, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(srcFile, now.Add(-time.Hour), now.Add(-time.Hour))
	_ = os.Chtimes(srcDir, now.Add(-time.Hour), now.Add(-time.Hour))

	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	env := &v202RollbackEnv{root: root, srcFile: srcFile, database: newTestDB(t), client: lc}
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = root
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = "/library/jav"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 5
	for i := range cfg.Categories {
		if cfg.Categories[i].ID == "jav" {
			cfg.Categories[i].OrganizeMode = mode
		}
	}
	if mutate != nil {
		mutate(&cfg)
	}
	if err := env.database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	env.cfg = cfg
	env.eng = New(env.database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return env.client, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	rec, err := env.eng.RunOnce(ctx, nil, "manual")
	if err != nil || rec == nil || rec.JavCount != 1 {
		t.Fatalf("RunOnce(%s) = (%+v, %v)", mode, rec, err)
	}
	env.runID = rec.ID
	return env
}

func (env *v202RollbackEnv) history(t *testing.T) db.HistoryItem {
	t.Helper()
	hists, _, err := env.database.QueryHistory(context.Background(), db.HistoryFilter{PageSize: 10})
	if err != nil || len(hists) != 1 {
		t.Fatalf("QueryHistory = (%d items, %v), want 1", len(hists), err)
	}
	return hists[0]
}

func v202ActionMeta(t *testing.T, act db.RunAction) runActionMeta {
	t.Helper()
	m, ok, err := parseRunActionMeta(act.MetaJSON)
	if err != nil || !ok {
		t.Fatalf("action #%d (%s) meta_json=%q: ok=%v err=%v", act.ID, act.ActionType, act.MetaJSON, ok, err)
	}
	return m
}

func TestV202Rollback_ActionsCarryStorageBoundIdentity(t *testing.T) {
	env := newV202RollbackEnv(t, config.OrganizeModeCopy, nil)
	actions, err := env.database.ListRunActions(context.Background(), env.runID)
	if err != nil || len(actions) == 0 {
		t.Fatalf("ListRunActions = (%v, %v)", actions, err)
	}
	wantInstance := storageInstanceID(env.cfg, env.client)
	if wantInstance == "" {
		t.Fatal("expected non-empty local storage instance id")
	}
	sawCopy := false
	for _, act := range actions {
		m := v202ActionMeta(t, act)
		if m.StorageInstanceID != wantInstance || !m.IdentityCaptured {
			t.Fatalf("action %s meta = %+v, want instance %q + captured identity", act.ActionType, m, wantInstance)
		}
		var raw map[string]any
		_ = json.Unmarshal([]byte(act.MetaJSON), &raw)
		for _, key := range []string{"storage_instance_id", "is_dir", "size", "mtime"} {
			if _, ok := raw[key]; !ok {
				t.Fatalf("meta_json %q missing key %q", act.MetaJSON, key)
			}
		}
		if act.ActionType == "copy" {
			sawCopy = true
			if m.IsDir || m.Size <= 0 || !storage.IsContentHash(m.Fingerprint) {
				t.Fatalf("copy meta = %+v, want file identity with sha256 fingerprint", m)
			}
		}
		if act.ActionType == "mkdir" && !m.IsDir {
			t.Fatalf("mkdir meta = %+v, want is_dir", m)
		}
	}
	if !sawCopy {
		t.Fatalf("expected a copy action, got %+v", actions)
	}
}

// (a) A run recorded on root A must never be replayed against root B with identical relative paths.
func TestV202Rollback_RefusesOtherStorageRoot(t *testing.T) {
	ctx := context.Background()
	env := newV202RollbackEnv(t, config.OrganizeModeCopy, nil)
	hist := env.history(t)
	targetA := v202OSPath(env.root, v202TargetRel)
	data, err := os.ReadFile(targetA)
	if err != nil {
		t.Fatalf("expected copy target on root A: %v", err)
	}
	stA, _ := os.Stat(targetA)

	// Root B: identical relative layout and identical bytes/mtime (identity alone could not tell them apart).
	rootB := t.TempDir()
	for _, d := range []string{"inbox/jav", "library/jav"} {
		if err := os.MkdirAll(filepath.Join(rootB, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	targetB := v202OSPath(rootB, v202TargetRel)
	if err := os.MkdirAll(filepath.Dir(targetB), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetB, data, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(targetB, stA.ModTime(), stA.ModTime())
	lcB, err := storage.NewLocalClient(rootB)
	if err != nil {
		t.Fatal(err)
	}
	cfg := env.cfg
	cfg.LocalRoot = rootB
	if err := env.database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	env.client = lcB

	rb, err := env.eng.RollbackRun(ctx, env.runID)
	if err != nil {
		t.Fatalf("RollbackRun err = %v", err)
	}
	if rb.OK || rb.Failed == 0 || rb.Reverted != 0 {
		t.Fatalf("RollbackRun on other root = %+v, want all actions refused", rb)
	}
	if !strings.Contains(strings.Join(rb.Errors, "\n"), "存储实例") {
		t.Fatalf("expected storage instance refusal, got %v", rb.Errors)
	}
	if got, err := os.ReadFile(targetB); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("root B target must be untouched: err=%v", err)
	}
	if _, err := os.Stat(filepath.Dir(targetB)); err != nil {
		t.Fatalf("root B dirs must be untouched: %v", err)
	}
	if _, err := os.Stat(targetA); err != nil {
		t.Fatalf("root A must not be touched either: %v", err)
	}
	if h, _ := env.database.GetHistory(ctx, hist.ID); h == nil || h.Action == "rolled_back" {
		t.Fatalf("history must not be marked rolled_back: %+v", h)
	}
}

// (b) copy target replaced by a directory, or by different content with same size + preserved mtime.
func TestV202Rollback_RefusesReplacedCopyTarget(t *testing.T) {
	ctx := context.Background()

	t.Run("replaced_by_directory", func(t *testing.T) {
		env := newV202RollbackEnv(t, config.OrganizeModeCopy, nil)
		target := v202OSPath(env.root, v202TargetRel)
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(target, 0o755); err != nil {
			t.Fatal(err)
		}
		userFile := filepath.Join(target, "user-data.txt")
		if err := os.WriteFile(userFile, []byte("precious"), 0o644); err != nil {
			t.Fatal(err)
		}
		rb, err := env.eng.RollbackRun(ctx, env.runID)
		if err != nil || rb.OK || rb.Failed == 0 {
			t.Fatalf("RollbackRun = (%+v, %v), want refusal", rb, err)
		}
		if st, err := os.Stat(target); err != nil || !st.IsDir() {
			t.Fatalf("replacement directory must survive: %v", err)
		}
		if _, err := os.Stat(userFile); err != nil {
			t.Fatalf("user file inside replacement directory must survive: %v", err)
		}
		if _, err := os.Stat(env.srcFile); err != nil {
			t.Fatalf("source must stay intact: %v", err)
		}
	})

	t.Run("same_size_same_mtime_middle_byte_changed", func(t *testing.T) {
		env := newV202RollbackEnv(t, config.OrganizeModeCopy, nil)
		target := v202OSPath(env.root, v202TargetRel)
		st, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		data[len(data)/2] ^= 0xFF
		if err := os.WriteFile(target, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(target, st.ModTime(), st.ModTime()); err != nil {
			t.Fatal(err)
		}
		if st2, _ := os.Stat(target); st2.Size() != st.Size() || st2.ModTime().Unix() != st.ModTime().Unix() {
			t.Fatalf("fixture must keep size+mtime: %v/%v vs %v/%v", st2.Size(), st2.ModTime(), st.Size(), st.ModTime())
		}
		rb, err := env.eng.RollbackRun(ctx, env.runID)
		if err != nil || rb.OK || rb.Failed == 0 {
			t.Fatalf("RollbackRun = (%+v, %v), want refusal", rb, err)
		}
		if !strings.Contains(strings.Join(rb.Errors, "\n"), "哈希") {
			t.Fatalf("expected content hash refusal, got %v", rb.Errors)
		}
		if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("modified target must survive unchanged: %v", err)
		}
	})
}

// (c) end-to-end: generated movie.nfo is captured after delivery; a user-added personal.nfo keeps the dir.
func TestV202Rollback_MkdirKeepsUserNFOAndDeletesGeneratedSidecars(t *testing.T) {
	ctx := context.Background()
	env := newV202RollbackEnv(t, config.OrganizeModeMove, func(cfg *config.AppConfig) {
		cfg.Artwork.GenerateNFO = true
		cfg.Artwork.Mode = config.ArtworkModeCloud
	})
	targetDir := filepath.Dir(v202OSPath(env.root, v202TargetRel))
	nfo := filepath.Join(targetDir, "movie.nfo")
	if _, err := os.Stat(nfo); err != nil {
		t.Fatalf("fixture expects run to deliver movie.nfo into %s: %v", targetDir, err)
	}
	actions, _ := env.database.ListRunActions(ctx, env.runID)
	targetDirRel := strings.TrimSuffix(v202TargetRel, "/SSIS-001.mp4")
	captured := false
	for _, act := range actions {
		if act.ActionType != "mkdir" || rollbackKey(act.DstID) != targetDirRel {
			continue
		}
		for _, sc := range v202ActionMeta(t, act).GeneratedSidecars {
			if sc.Path == targetDirRel+"/movie.nfo" && storage.IsContentHash(sc.Fingerprint) {
				captured = true
			}
		}
	}
	if !captured {
		t.Fatalf("mkdir action must record generated movie.nfo (recorded after delivery), actions=%+v", actions)
	}

	personal := filepath.Join(targetDir, "personal.nfo")
	if err := os.WriteFile(personal, []byte("<movie><title>mine</title></movie>"), 0o644); err != nil {
		t.Fatal(err)
	}
	rb, err := env.eng.RollbackRun(ctx, env.runID)
	if err != nil {
		t.Fatalf("RollbackRun err = %v", err)
	}
	if rb.Failed != 0 || rb.OK || len(rb.Errors) == 0 {
		t.Fatalf("RollbackRun = %+v, want kept-dir notice without action failure", rb)
	}
	if _, err := os.Stat(env.srcFile); err != nil {
		t.Fatalf("moved video must be restored to source: %v", err)
	}
	if _, err := os.Stat(nfo); !os.IsNotExist(err) {
		t.Fatalf("generated movie.nfo must be removed, stat err=%v", err)
	}
	if _, err := os.Stat(personal); err != nil {
		t.Fatalf("user personal.nfo must be preserved: %v", err)
	}
	if h, err := env.database.GetHistory(ctx, env.history(t).ID); err != nil || h.Action != "rolled_back" {
		t.Fatalf("history must be marked rolled_back when only non-empty dir kept, got (%+v, %v)", h, err)
	}
	if items, _, err := env.database.QueryMediaItems(ctx, db.MediaFilter{PageSize: 10}); err != nil || len(items) != 0 {
		t.Fatalf("media_items must be cleaned when video rolled back, got (%+v, %v)", items, err)
	}
}

// (c) direct: exact generated sidecar list (incl. nested extrafanart) vs user-modified poster.
func TestV202Rollback_MkdirGeneratedSidecarsIdentityChecked(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*Engine, *db.DB, string, int64, storage.Client) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "library", "jav", "ABC-123", "extrafanart"), 0o755); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, "library", "jav", "ABC-123")
		lc, err := storage.NewLocalClient(root)
		if err != nil {
			t.Fatal(err)
		}
		tracked := cover.TrackArtifacts(ctx)
		svc := cover.NewService(t.TempDir())
		for name, body := range map[string]string{
			"movie.nfo":                     "<movie><title>generated</title></movie>",
			"poster.jpg":                    "generated-poster",
			"extrafanart/extrafanart-1.jpg": "generated-extra",
		} {
			_, warns, err := svc.DeliverArtifact(tracked, "", "", config.CoverModeCloud, "ABC-123", "/library/jav/ABC-123", name, []byte(body), "fail_if_exists", lc, nil)
			if err != nil || len(warns) > 0 {
				t.Fatalf("deliver: %v %v", warns, err)
			}
		}
		database := newTestDB(t)
		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendLocal
		cfg.LocalRoot = root
		cfg.JavInbox = "/inbox/jav"
		cfg.JavLibrary = "/library/jav"
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
			WithOpDelayOverride(0, 0),
		)
		const runID = 4242
		eng.recordRunActions(tracked, cfg, lc, runID, 0, []db.RunAction{{
			Seq: 1, ActionType: "mkdir", DstID: "/library/jav/ABC-123", NewName: "ABC-123", ParentID: "/library/jav",
		}})
		return eng, database, dir, runID, lc
	}

	t.Run("clean_rollback_removes_generated_only", func(t *testing.T) {
		eng, database, dir, runID, _ := setup(t)
		acts, _ := database.ListRunActions(ctx, runID)
		if len(acts) != 1 {
			t.Fatalf("actions = %+v", acts)
		}
		m := v202ActionMeta(t, acts[0])
		if len(m.GeneratedSidecars) != 3 || len(m.GeneratedDirs) != 1 {
			t.Fatalf("meta = %+v, want 3 sidecars + extrafanart dir", m)
		}
		rb, err := eng.RollbackRun(ctx, runID)
		if err != nil || !rb.OK || rb.Failed != 0 || rb.Reverted != 1 {
			t.Fatalf("RollbackRun = (%+v, %v)", rb, err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("created dir must be removed after clean rollback, err=%v", err)
		}
	})

	t.Run("user_modified_poster_and_personal_nfo_kept", func(t *testing.T) {
		eng, _, dir, runID, _ := setup(t)
		if err := os.WriteFile(filepath.Join(dir, "poster.jpg"), []byte("USER-poster-edit"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "personal.nfo"), []byte("<movie/>"), 0o644); err != nil {
			t.Fatal(err)
		}
		rb, err := eng.RollbackRun(ctx, runID)
		if err != nil || rb.OK || rb.Failed != 1 {
			t.Fatalf("RollbackRun = (%+v, %v), want 1 failure", rb, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "movie.nfo")); !os.IsNotExist(err) {
			t.Fatalf("unchanged generated movie.nfo must be removed, err=%v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "extrafanart")); !os.IsNotExist(err) {
			t.Fatalf("generated extrafanart dir must be removed, err=%v", err)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "poster.jpg")); err != nil || string(b) != "USER-poster-edit" {
			t.Fatalf("user-modified poster must be preserved: %q %v", b, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "personal.nfo")); err != nil {
			t.Fatalf("personal.nfo must be preserved: %v", err)
		}
	})

	t.Run("legacy_action_without_meta_never_deletes_contents", func(t *testing.T) {
		eng, database, dir, _, _ := setup(t)
		const legacyRun = 777
		if err := database.InsertRunAction(ctx, &db.RunAction{RunID: legacyRun, Seq: 1, ActionType: "mkdir", Backend: "local", DstID: "/library/jav/ABC-123", Status: "applied"}); err != nil {
			t.Fatal(err)
		}
		rb, err := eng.RollbackRun(ctx, legacyRun)
		if err != nil || rb.OK || rb.Failed != 1 {
			t.Fatalf("RollbackRun(legacy) = (%+v, %v), want refusal", rb, err)
		}
		for _, name := range []string{"movie.nfo", "poster.jpg", "extrafanart/extrafanart-1.jpg"} {
			if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
				t.Fatalf("legacy rollback must not delete %s: %v", name, err)
			}
		}
	})
}

// (d) a clean rollback removes media_items linked to the rolled back history.
func TestV202Rollback_CleanRollbackDeletesMediaItems(t *testing.T) {
	ctx := context.Background()
	env := newV202RollbackEnv(t, config.OrganizeModeCopy, nil)
	hist := env.history(t)
	itemsForHistory := func() []db.MediaItem {
		items, _, err := env.database.QueryMediaItems(ctx, db.MediaFilter{PageSize: 200})
		if err != nil {
			t.Fatal(err)
		}
		var out []db.MediaItem
		for _, it := range items {
			if it.HistoryID == hist.ID {
				out = append(out, it)
			}
		}
		return out
	}
	if len(itemsForHistory()) == 0 {
		if err := env.database.UpsertMediaItem(ctx, &db.MediaItem{HistoryID: hist.ID, ItemKey: "test:v202:ssis-001", CategoryID: "jav", Number: "SSIS-001"}); err != nil {
			t.Fatal(err)
		}
	}
	before := itemsForHistory()
	if len(before) == 0 {
		t.Fatal("fixture expects a media_item linked to the history")
	}
	rb, err := env.eng.RollbackRun(ctx, env.runID)
	if err != nil || !rb.OK || rb.Failed != 0 {
		t.Fatalf("RollbackRun = (%+v, %v)", rb, err)
	}
	if _, err := os.Stat(v202OSPath(env.root, v202TargetRel)); !os.IsNotExist(err) {
		t.Fatalf("copy target must be removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(env.root, "library", "jav", "三上悠亚")); !os.IsNotExist(err) {
		t.Fatalf("created dirs must be removed, err=%v", err)
	}
	if _, err := os.Stat(env.srcFile); err != nil {
		t.Fatalf("source must stay intact: %v", err)
	}
	if h, _ := env.database.GetHistory(ctx, hist.ID); h == nil || h.Action != "rolled_back" {
		t.Fatalf("history must be rolled_back: %+v", h)
	}
	if left := itemsForHistory(); len(left) != 0 {
		t.Fatalf("media_items for rolled back history must be deleted, left=%+v", left)
	}
	if got, err := env.database.GetMediaItemByKey(ctx, before[0].ItemKey); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("media item must be deleted after rollback, got (%+v, %v)", got, err)
	}
}
