package actor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/nfo"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestMergeAndRenameSyncMediaItemNFOAndDiskFiles(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	localRoot := t.TempDir()
	strmRoot := t.TempDir()

	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = localRoot
	cfg.Cover.Mode = config.ArtworkModeBoth
	cfg.Cover.LocalStrmRoot = strmRoot
	cfg.Artwork.Mode = config.ArtworkModeBoth
	cfg.Artwork.GenerateNFO = true
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	svc := NewDefault(database, dataDir)

	localClient, err := storage.NewLocalClient(localRoot)
	if err != nil {
		t.Fatal(err)
	}
	scope := db.NormalizeStorageScope(storage.InstanceID(cfg, localClient))
	root := &db.LibraryRoot{
		Name:         "Local",
		CategoryID:   "jav",
		Backend:      config.BackendLocal,
		RootKind:     "library",
		RootPath:     localRoot,
		StorageScope: scope,
	}
	if err := database.UpsertLibraryRoot(ctx, root); err != nil {
		t.Fatal(err)
	}

	movieRel := "SSIS-888"
	targetDir := filepath.Join(localRoot, movieRel)
	strmDir := filepath.Join(strmRoot, movieRel)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(strmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initialNFO := `<?xml version="1.0" encoding="UTF-8"?>
<movie>
  <title>Test Movie</title>
  <num>SSIS-888</num>
  <actor>
    <name>Yua Mikami</name>
    <role>Lead</role>
  </actor>
  <custom_keep>preserve-me</custom_keep>
</movie>`
	if err := os.WriteFile(filepath.Join(targetDir, "movie.nfo"), []byte(initialNFO), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(strmDir, "movie.nfo"), []byte(initialNFO), 0o644); err != nil {
		t.Fatal(err)
	}

	targetDirID, err := localClient.ResolveDir(ctx, "/"+movieRel)
	if err != nil {
		t.Fatal(err)
	}
	item := &db.MediaItem{
		RootID:       root.ID,
		ItemKey:      db.CanonicalMediaItemKeyForScope(scope, targetDir, "jav:SSIS-888"),
		CategoryID:   "jav",
		Number:       "SSIS-888",
		Title:        "Test Movie",
		Actors:       []string{"Yua Mikami"},
		TargetDir:    filepath.ToSlash(targetDir),
		TargetDirID:  targetDirID,
		NFOXML:       initialNFO,
		StorageScope: scope,
	}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}

	targetActor, err := svc.UpsertActor(ctx, ActorInput{Name: "三上悠亜"})
	if err != nil {
		t.Fatal(err)
	}
	srcActor, err := svc.UpsertActor(ctx, ActorInput{Name: "Yua Mikami"})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.SetMediaActors(ctx, item.ID, []db.MediaActorLink{{ActorID: srcActor.ID}}); err != nil {
		t.Fatal(err)
	}

	// 1. Merge srcActor into targetActor -> DB nfo_xml, cloud/local movie.nfo, and strm movie.nfo must update.
	merged, err := svc.MergeActors(ctx, targetActor.ID, []int64{srcActor.ID})
	if err != nil {
		t.Fatalf("MergeActors: %v", err)
	}
	if merged.NFOSynced != 1 || len(merged.NFOWarnings) != 0 {
		t.Fatalf("expected NFOSynced=1 with no warnings, got synced=%d warns=%v", merged.NFOSynced, merged.NFOWarnings)
	}

	updatedItem, err := database.GetMediaItem(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(updatedItem.NFOXML, "<name>三上悠亜</name>") || strings.Contains(updatedItem.NFOXML, "Yua Mikami") || !strings.Contains(updatedItem.NFOXML, "preserve-me") {
		t.Fatalf("unexpected DB nfo_xml after merge:\n%s", updatedItem.NFOXML)
	}
	for _, p := range []string{filepath.Join(targetDir, "movie.nfo"), filepath.Join(strmDir, "movie.nfo")} {
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Fatalf("read %s: %v", p, rerr)
		}
		if !strings.Contains(string(raw), "<name>三上悠亜</name>") || strings.Contains(string(raw), "Yua Mikami") {
			t.Fatalf("disk NFO %s not updated:\n%s", p, string(raw))
		}
	}

	// 2. Rename targetActor via UpsertActor (new normalized name) -> syncs NFO again.
	renamed, err := svc.UpsertActor(ctx, ActorInput{ID: targetActor.ID, Name: "三上悠亚"})
	if err != nil {
		t.Fatalf("UpsertActor rename: %v", err)
	}
	if renamed.NFOSynced != 1 {
		t.Fatalf("expected NFOSynced=1 on rename, got %+v", renamed)
	}
	afterRenameItem, err := database.GetMediaItem(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := nfo.Parse([]byte(afterRenameItem.NFOXML))
	if err != nil || len(doc.Actors) != 1 || doc.Actors[0].Name != "三上悠亚" {
		t.Fatalf("expected parsed NFO actor 三上悠亚, got doc=%+v err=%v", doc, err)
	}

	// 3. Same-normalized-name casing change via UpsertActor -> still syncs actors_json + NFO.
	latin, err := svc.UpsertActor(ctx, ActorInput{Name: "sakura momo"})
	if err != nil {
		t.Fatal(err)
	}
	item2 := &db.MediaItem{ItemKey: "k-case", Number: "IPX-100", Title: "Case Movie", Actors: []string{"sakura momo"}}
	if err := database.UpsertMediaItem(ctx, item2); err != nil {
		t.Fatal(err)
	}
	if err := database.SetMediaActors(ctx, item2.ID, []db.MediaActorLink{{ActorID: latin.ID}}); err != nil {
		t.Fatal(err)
	}
	casingView, err := svc.UpsertActor(ctx, ActorInput{ID: latin.ID, Name: "Sakura Momo"})
	if err != nil {
		t.Fatalf("UpsertActor casing rename: %v", err)
	}
	if casingView.NFOSynced != 1 {
		t.Fatalf("expected NFOSynced=1 on casing rename, got %+v", casingView)
	}
	reloaded2, err := database.GetMediaItem(ctx, item2.ID)
	if err != nil || !slices.Equal(reloaded2.Actors, []string{"Sakura Momo"}) || !strings.Contains(reloaded2.NFOXML, "<name>Sakura Momo</name>") {
		t.Fatalf("expected item2 synced after casing rename, got %+v", reloaded2)
	}
}

func TestMergeActorsNFOSyncErrorIsNonFatal(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	svc := New(
		database,
		func(context.Context) (config.AppConfig, error) {
			return config.AppConfig{}, errors.New("config unavailable")
		},
		func(config.AppConfig) EmbyClient { return newFakeEmbyClient() },
		dataDir,
	)

	target, _ := svc.UpsertActor(ctx, ActorInput{Name: "MainActor"})
	src, _ := svc.UpsertActor(ctx, ActorInput{Name: "AliasActor"})
	item := &db.MediaItem{ItemKey: "nf-1", Number: "ABP-999", Title: "NonFatal Movie"}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := database.SetMediaActors(ctx, item.ID, []db.MediaActorLink{{ActorID: src.ID}}); err != nil {
		t.Fatal(err)
	}

	preview, err := svc.MergeActors(ctx, target.ID, []int64{src.ID})
	if err != nil {
		t.Fatalf("MergeActors should succeed even when config fails: %v", err)
	}
	if preview.NFOSynced != 1 || len(preview.NFOWarnings) == 0 {
		t.Fatalf("expected DB NFO synced with non-fatal warning, got synced=%d warns=%v", preview.NFOSynced, preview.NFOWarnings)
	}
	got, err := database.GetMediaItem(ctx, item.ID)
	if err != nil || !strings.Contains(got.NFOXML, "<name>MainActor</name>") {
		t.Fatalf("expected DB nfo_xml updated despite config warning, got %+v err=%v", got, err)
	}
}
