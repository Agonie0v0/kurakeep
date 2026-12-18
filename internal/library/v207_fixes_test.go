package library

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/nfo"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestArtworkCandidateWhitelistSymlinkSizeAndXSS(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)
	strmRoot := t.TempDir()

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = libRoot
	cfg.Cover.Mode = config.ArtworkModeLocalStrm
	cfg.Cover.LocalStrmRoot = strmRoot
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	workDir := filepath.Join(libRoot, "SSIS-701")
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.WriteFile(filepath.Join(workDir, "SSIS-701.mp4"), []byte("video"), 0o644)

	svc := New(d, covSvc, nil, Options{DataDir: dataDir})
	root, err := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	items, _, err := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if err != nil || len(items) != 1 {
		t.Fatalf("ListItems: %+v err=%v", items, err)
	}
	itemID := items[0].ID

	// 1. candidateFilenamesForKind strict whitelist
	for _, valid := range []string{"poster", "thumb", "fanart", "trailer", "nfo", "extrafanart/extrafanart-1.jpg"} {
		if cands, err := candidateFilenamesForKind(valid); err != nil || len(cands) == 0 {
			t.Fatalf("expected valid kind %q to succeed, got %v err=%v", valid, cands, err)
		}
	}
	for _, bad := range []string{
		"", "extrafanart", "../secret.txt", "a/b", `a\b`, "poster\x00.jpg",
		"extrafanart/", "extrafanart/.", "extrafanart/..", "extrafanart/../x.jpg", "extrafanart/sub/x.jpg",
	} {
		if _, err := candidateFilenamesForKind(bad); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("expected ErrInvalidArgument for %q, got %v", bad, err)
		}
		if _, _, err := svc.GetArtworkBytes(ctx, itemID, bad); bad != "" && !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("GetArtworkBytes(%q) expected ErrInvalidArgument, got %v", bad, err)
		}
	}

	// 2. detectContentType blocks HTML / SVG / active XSS
	if ct := detectContentType([]byte(`<html><script>alert(1)</script></html>`), "poster.jpg"); ct != "application/octet-stream" {
		t.Fatalf("HTML disguised as .jpg returned %q", ct)
	}
	if ct := detectContentType([]byte(`<?xml version="1.0"?><svg onload="alert(1)"></svg>`), "evil.svg"); ct != "application/octet-stream" {
		t.Fatalf("SVG returned %q", ct)
	}
	if ct := detectContentType([]byte(`<?xml version="1.0"?><svg onload="alert(1)"></svg>`), "movie.nfo"); ct != "application/octet-stream" {
		t.Fatalf("SVG inside .nfo returned %q", ct)
	}
	if ct := detectContentType([]byte(`<?xml version="1.0"?><movie><title>OK</title></movie>`), "movie.nfo"); ct != "application/xml" {
		t.Fatalf("valid NFO returned %q", ct)
	}
	if ct := detectContentType(makeTestJPEG(20, 20, color.RGBA{1, 2, 3, 255}), "poster.jpg"); ct != "image/jpeg" {
		t.Fatalf("valid JPEG returned %q", ct)
	}

	// 3. Valid extrafanart/<cleanBaseName> works via LocalStrmRoot
	extraDir := filepath.Join(strmRoot, "SSIS-701", "extrafanart")
	_ = os.MkdirAll(extraDir, 0o755)
	_ = os.WriteFile(filepath.Join(extraDir, "extrafanart-1.jpg"), makeTestJPEG(30, 30, color.RGBA{9, 9, 9, 255}), 0o644)
	gotExtra, ctExtra, err := svc.GetArtworkBytes(ctx, itemID, "extrafanart/extrafanart-1.jpg")
	if err != nil || len(gotExtra) == 0 || ctExtra != "image/jpeg" {
		t.Fatalf("GetArtworkBytes extrafanart failed: len=%d ct=%q err=%v", len(gotExtra), ctExtra, err)
	}

	// 4. Oversized file (> 50 MiB) is rejected
	bigFile := filepath.Join(strmRoot, "SSIS-701", "thumb.jpg")
	f, err := os.Create(bigFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxArtworkReadBytes + 1024); err != nil {
		f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	if _, _, err := svc.GetArtworkBytes(ctx, itemID, "thumb"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for >50MiB artwork, got %v", err)
	}

	// 5. Symlink pointing outside LocalStrmRoot is rejected (when OS supports creating symlinks)
	outsideSecret := filepath.Join(t.TempDir(), "secret.jpg")
	_ = os.WriteFile(outsideSecret, makeTestJPEG(10, 10, color.RGBA{1, 1, 1, 255}), 0o644)
	linkPath := filepath.Join(strmRoot, "SSIS-701", "fanart.jpg")
	if symErr := os.Symlink(outsideSecret, linkPath); symErr == nil {
		if _, _, err := svc.GetArtworkBytes(ctx, itemID, "fanart"); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("expected ErrInvalidArgument for escaping symlink, got %v", err)
		}
	}
}

func TestManualCropPosterRespectsExplicitSource(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	workDir := filepath.Join(libRoot, "IPX-888")
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.WriteFile(filepath.Join(workDir, "IPX-888.mp4"), []byte("video"), 0o644)

	svc := New(d, covSvc, nil, Options{DataDir: dataDir})
	root, _ := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	_, _ = svc.ScanRoot(ctx, root.ID)
	items, _, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	itemID := items[0].ID

	// Poster is pure RED (600x900), Fanart is pure BLUE (1200x800).
	redPoster := makeTestJPEG(600, 900, color.RGBA{R: 230, G: 10, B: 10, A: 255})
	blueFanart := makeTestJPEG(1200, 800, color.RGBA{R: 10, G: 20, B: 230, A: 255})
	if _, err := svc.UploadArtwork(ctx, itemID, "poster", redPoster); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UploadArtwork(ctx, itemID, "fanart", blueFanart); err != nil {
		t.Fatal(err)
	}

	// Crop rectangle (50, 50, 300, 450) fits inside BOTH poster and fanart.
	// Explicit source="fanart" MUST crop from blue fanart, not red poster!
	if _, err := svc.ManualCropPoster(ctx, itemID, 50, 50, 300, 450, "fanart"); err != nil {
		t.Fatalf("ManualCropPoster(fanart): %v", err)
	}
	croppedBytes, _, err := svc.GetArtworkBytes(ctx, itemID, "poster")
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(croppedBytes))
	if err != nil {
		t.Fatal(err)
	}
	r, _, b, _ := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA()
	if b>>8 < 180 || r>>8 > 80 {
		t.Fatalf("expected blue pixel from fanart crop, got R=%d B=%d", r>>8, b>>8)
	}

	// Invalid source or coordinates must be rejected
	if _, err := svc.ManualCropPoster(ctx, itemID, 0, 0, 100, 100, "thumb"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for source=thumb, got %v", err)
	}
	if _, err := svc.ManualCropPoster(ctx, itemID, -1, 0, 100, 100, "fanart"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for negative x, got %v", err)
	}
}

func TestBackfillLargeLibraryOldItemsNFOExistingAssetsAndAsyncLock(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	cfg, _ := d.LoadConfig(ctx)
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = libRoot
	cfg.Artwork.Mode = config.ArtworkModeCloud
	if err := d.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	lc, err := storage.NewLocalClient(libRoot)
	if err != nil {
		t.Fatal(err)
	}
	scope := db.NormalizeStorageScope(storage.InstanceID(cfg, lc))

	root := &db.LibraryRoot{
		Name: "BigLib", CategoryID: "jav", Backend: config.BackendLocal,
		RootKind: "library", RootPath: libRoot, StorageScope: scope,
	}
	if err := d.UpsertLibraryRoot(ctx, root); err != nil {
		t.Fatal(err)
	}

	// Create 3 old items missing NFO (already have poster/thumb/fanart present in DB!) + 220 newer complete items.
	var oldIDs []int64
	for i := 1; i <= 223; i++ {
		num := fmt.Sprintf("BIG-%04d", i)
		dir := filepath.Join(libRoot, num)
		_ = os.MkdirAll(dir, 0o755)
		dirID, _ := lc.ResolveDir(ctx, "/"+num)
		it := &db.MediaItem{
			RootID:       root.ID,
			ItemKey:      db.CanonicalMediaItemKeyForScope(scope, dir, "jav:"+num),
			CategoryID:   "jav",
			Number:       num,
			Title:        "Title " + num,
			Provider:     "FAKE",
			TargetDir:    filepath.ToSlash(dir),
			TargetDirID:  dirID,
			StorageScope: scope,
			IngestedAt:   int64(1000 + i),
		}
		if err := d.UpsertMediaItem(ctx, it); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"poster", "thumb", "fanart"} {
			_ = d.UpsertMediaAsset(ctx, &db.MediaAsset{MediaItemID: it.ID, Kind: k, AssetKey: k, Status: "present"})
		}
		if i <= 3 {
			oldIDs = append(oldIDs, it.ID)
		} else {
			_ = d.UpsertMediaAsset(ctx, &db.MediaAsset{MediaItemID: it.ID, Kind: "nfo", AssetKey: "nfo", Status: "present"})
		}
	}

	startedScrape := make(chan struct{})
	releaseScrape := make(chan struct{})
	imgBytes := makeTestJPEG(400, 600, color.RGBA{50, 150, 50, 255})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(imgBytes)
	}))
	defer srv.Close()
	dl := artwork.NewDownloader()
	dl.AllowHosts = []string{strings.TrimPrefix(srv.URL, "http://")}

	svc := New(d, covSvc, nil, Options{
		DataDir:  dataDir,
		Images:   dl,
		Trailers: dl,
		ScraperFactory: func(config.AppConfig) (*scraper.Engine, error) {
			eng, err := scraper.New(scraper.Config{ProviderPriority: []string{"FAKE"}})
			if err != nil {
				return nil, err
			}
			eng.Register(blockingFakeProvider{
				started: startedScrape,
				release: releaseScrape,
			})
			return eng, nil
		},
	})

	// 1. selectBackfillItems with default Limit(200) must find the 3 old items despite 220 complete newer items!
	selected, err := svc.selectBackfillItems(ctx, BackfillOptions{RootID: root.ID}, []string{"nfo", "poster", "thumb", "fanart"})
	if err != nil {
		t.Fatalf("selectBackfillItems: %v", err)
	}
	if len(selected) != 3 {
		t.Fatalf("expected 3 old missing items, got %d", len(selected))
	}

	// 2. RunBackfill for kinds=["nfo"] only must preserve existing present poster/thumb/fanart in generated movie.nfo!
	close(releaseScrape)
	res, err := svc.RunBackfill(ctx, BackfillOptions{RootID: root.ID, Kinds: []string{"nfo"}})
	if err != nil || len(res.Jobs) != 3 {
		t.Fatalf("RunBackfill nfo: res=%+v err=%v", res, err)
	}
	for _, id := range oldIDs {
		it, _ := d.GetMediaItem(ctx, id)
		doc, perr := nfo.Parse([]byte(it.NFOXML))
		if perr != nil {
			t.Fatalf("parse generated nfo for %d: %v", id, perr)
		}
		if doc.Poster != "poster.jpg" || doc.Thumb != "thumb.jpg" || len(doc.Fanart) == 0 || doc.Fanart[0] != "fanart.jpg" {
			t.Fatalf("existing present assets dropped from movie.nfo: %+v", doc)
		}
	}

	// 3. StartBackfillAsync sets Running=true synchronously and rejects concurrent run with ErrBusy!
	blockRel := make(chan struct{})
	blockStart := make(chan struct{})
	svcAsync := New(d, covSvc, nil, Options{
		DataDir: dataDir,
		ScraperFactory: func(config.AppConfig) (*scraper.Engine, error) {
			eng, _ := scraper.New(scraper.Config{ProviderPriority: []string{"FAKE"}})
			eng.Register(blockingFakeProvider{started: blockStart, release: blockRel})
			return eng, nil
		},
	})
	// Force item 1 missing poster so scrape runs and blocks on blockRel.
	_ = d.UpsertMediaAsset(ctx, &db.MediaAsset{MediaItemID: oldIDs[0], Kind: "poster", AssetKey: "poster", Status: "missing"})
	prog, err := svcAsync.StartBackfillAsync(ctx, BackfillOptions{ItemIDs: []int64{oldIDs[0]}, Kinds: []string{"poster"}})
	if err != nil || !prog.Running {
		t.Fatalf("StartBackfillAsync expected Running=true, got prog=%+v err=%v", prog, err)
	}
	if _, err := svcAsync.StartBackfillAsync(ctx, BackfillOptions{ItemIDs: []int64{oldIDs[0]}, Kinds: []string{"poster"}}); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy on concurrent StartBackfillAsync, got %v", err)
	}
	select {
	case <-blockStart:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for async backfill to reach scraper")
	}
	close(blockRel)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !svcAsync.GetBackfillProgress().Running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if svcAsync.GetBackfillProgress().Running {
		t.Fatal("expected async backfill to finish after releasing scraper")
	}
}

func TestRescrapeRespectsLockedFieldAliases(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	workDir := filepath.Join(libRoot, "SSIS-909")
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.WriteFile(filepath.Join(workDir, "SSIS-909.mp4"), []byte("video"), 0o644)

	svc := New(d, covSvc, nil, Options{
		DataDir: dataDir,
		ScraperFactory: func(config.AppConfig) (*scraper.Engine, error) {
			eng, err := scraper.New(scraper.Config{ProviderPriority: []string{"FAKE"}})
			if err != nil {
				return nil, err
			}
			eng.Register(rescrapeMockProvider{
				searchNum: "SSIS-909",
				movie: metadata.Movie{
					ID:            "f909",
					Number:        "SSIS-909",
					Title:         "Scraped Title",
					OriginalTitle: "Scraped Orig",
					Summary:       "Scraped Summary",
					ReleaseDate:   "2026-12-01",
					Runtime:       200,
					Maker:         "Scraped Maker",
					Series:        "Scraped Series",
				},
			})
			return eng, nil
		},
	})
	root, _ := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	_, _ = svc.ScanRoot(ctx, root.ID)
	items, _, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	itemID := items[0].ID

	customNum := "CUSTOM-909"
	origTitle := "Keep Orig"
	summary := "Keep Summary"
	rel := "2020-05-01"
	yr := 2020
	rt := 111
	ser := "Keep Series"
	_, err := svc.UpdateItemMeta(ctx, itemID, ItemMetaUpdate{
		Number:        &customNum,
		OriginalTitle: &origTitle,
		Summary:       &summary,
		ReleaseDate:   &rel,
		Year:          &yr,
		Runtime:       &rt,
		Series:        &ser,
		LockFields:    []string{"number", "original_title", "summary", "release_date", "year", "runtime", "series"},
	})
	if err != nil {
		t.Fatal(err)
	}

	noArt := false
	yesNFO := true
	res, err := svc.RescrapeItem(ctx, itemID, RescrapeOptions{
		Number:          "SSIS-909",
		Providers:       []string{"FAKE"},
		ForceProviders:  true,
		DownloadArtwork: &noArt,
		WriteNFO:        &yesNFO,
	})
	if err != nil {
		t.Fatalf("RescrapeItem: %v", err)
	}
	got := res.Item.Item
	if got.Number != "CUSTOM-909" || got.OriginalTitle != "Keep Orig" || got.Summary != "Keep Summary" ||
		got.ReleaseDate != "2020-05-01" || got.Year != 2020 || got.Runtime != 111 || got.Series != "Keep Series" {
		t.Fatalf("locked alias fields were overwritten: %+v", got)
	}
	if got.Maker != "Scraped Maker" || got.Title != "Scraped Title" {
		t.Fatalf("unlocked fields were not updated: maker=%q title=%q", got.Maker, got.Title)
	}
	doc, err := nfo.Parse([]byte(got.NFOXML))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Plot != "Keep Summary" || doc.OriginalTitle != "Keep Orig" || doc.Premiered != "2020-05-01" ||
		doc.Year != "2020" || doc.Runtime != 111 || doc.Set != "Keep Series" || doc.Num != "CUSTOM-909" {
		t.Fatalf("NFO locked alias fields were overwritten: %+v", doc)
	}
}

type rescrapeMockProvider struct {
	searchNum string
	movie     metadata.Movie
}

func (p rescrapeMockProvider) Name() string { return "FAKE" }
func (p rescrapeMockProvider) Search(_ context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	if !strings.EqualFold(q.Number, p.searchNum) && !strings.EqualFold(q.Identity.Canonical, p.searchNum) {
		return nil, metadata.ErrNotFound
	}
	return []metadata.SearchCandidate{{Provider: "FAKE", ID: p.movie.ID, Number: p.searchNum, Title: p.movie.Title, Score: 100}}, nil
}
func (p rescrapeMockProvider) GetMovie(_ context.Context, id string) (*metadata.Movie, error) {
	if id != p.movie.ID {
		return nil, metadata.ErrNotFound
	}
	cp := p.movie
	return &cp, nil
}

type blockingFakeProvider struct {
	started chan struct{}
	release chan struct{}
}

func (p blockingFakeProvider) Name() string { return "FAKE" }
func (p blockingFakeProvider) Search(_ context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	num := q.Number
	if num == "" {
		num = q.Identity.Canonical
	}
	return []metadata.SearchCandidate{{Provider: "FAKE", ID: num, Number: num, Title: "Blocked " + num, Score: 100}}, nil
}
func (p blockingFakeProvider) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	select {
	case <-p.started:
	default:
		close(p.started)
	}
	select {
	case <-p.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &metadata.Movie{ID: id, Number: id, Title: "Movie " + id, Provider: "FAKE"}, nil
}

var _ = image.Rect
