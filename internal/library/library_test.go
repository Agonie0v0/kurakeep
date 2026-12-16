package library

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
	"golang.org/x/text/encoding/simplifiedchinese"
)

func makeTestJPEG(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			col := c
			if (x+y)%17 == 0 {
				col.R ^= 0x33
				col.G ^= 0x22
			}
			img.SetRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
	return buf.Bytes()
}

func makeFakeMP4() []byte {
	b := make([]byte, 32)
	copy(b[4:8], "ftyp")
	copy(b[8:12], "isom")
	return b
}

type fakeProber struct {
	fn func(src *storage.DownloadSource) (*cover.MediaProbeInfo, error)
}

func (f fakeProber) ProbeMediaInfo(_ context.Context, src *storage.DownloadSource) (*cover.MediaProbeInfo, error) {
	return f.fn(src)
}

type fakeScrapeProvider struct {
	name  string
	movie metadata.Movie
}

func (p fakeScrapeProvider) Name() string { return p.name }

func (p fakeScrapeProvider) Search(_ context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	if !strings.EqualFold(q.Identity.Canonical, p.movie.Number) && !strings.EqualFold(q.Number, p.movie.Number) {
		return nil, metadata.ErrNotFound
	}
	return []metadata.SearchCandidate{{
		ID:       p.movie.ID,
		Number:   p.movie.Number,
		Title:    p.movie.Title,
		Provider: p.name,
		Score:    100,
	}}, nil
}

func (p fakeScrapeProvider) GetMovie(_ context.Context, id string) (*metadata.Movie, error) {
	if id != p.movie.ID {
		return nil, metadata.ErrNotFound
	}
	cp := p.movie
	return &cp, nil
}

type failingStorageClient struct {
	*storage.LocalClient
	offline bool
}

func (c *failingStorageClient) TestConnection(ctx context.Context) error {
	if c.offline {
		return errors.New("mount unreachable")
	}
	return c.LocalClient.TestConnection(ctx)
}

type fakeNoLinkClient struct {
	*storage.LocalClient
}

// Wrap only Client methods so FileLinkClient/FileCopyClient are NOT implemented (like 115).
type minimalClient struct {
	inner storage.Client
}

func (m minimalClient) BackendName() string                      { return config.Backend115 }
func (m minimalClient) TestConnection(ctx context.Context) error { return m.inner.TestConnection(ctx) }
func (m minimalClient) ResolveDir(ctx context.Context, r string) (string, error) {
	return m.inner.ResolveDir(ctx, r)
}
func (m minimalClient) ListDir(ctx context.Context, id string) ([]storage.Entry, error) {
	return m.inner.ListDir(ctx, id)
}
func (m minimalClient) Mkdir(ctx context.Context, p, n string, pa *storage.Pacer) (string, error) {
	return m.inner.Mkdir(ctx, p, n, pa)
}
func (m minimalClient) Rename(ctx context.Context, id, nn string, pa *storage.Pacer) error {
	return m.inner.Rename(ctx, id, nn, pa)
}
func (m minimalClient) Move(ctx context.Context, id, td string, pa *storage.Pacer) error {
	return m.inner.Move(ctx, id, td, pa)
}
func (m minimalClient) Delete(ctx context.Context, ids []string, pa *storage.Pacer, w string) error {
	return m.inner.Delete(ctx, ids, pa, w)
}

type minimalLocalClient struct {
	inner *storage.LocalClient
}

func (m minimalLocalClient) BackendName() string { return config.BackendLocal }
func (m minimalLocalClient) StorageInstanceID() string {
	return m.inner.StorageInstanceID()
}
func (m minimalLocalClient) TestConnection(ctx context.Context) error {
	return m.inner.TestConnection(ctx)
}
func (m minimalLocalClient) ResolveDir(ctx context.Context, r string) (string, error) {
	return m.inner.ResolveDir(ctx, r)
}
func (m minimalLocalClient) ListDir(ctx context.Context, id string) ([]storage.Entry, error) {
	return m.inner.ListDir(ctx, id)
}
func (m minimalLocalClient) Mkdir(ctx context.Context, p, n string, pa *storage.Pacer) (string, error) {
	return m.inner.Mkdir(ctx, p, n, pa)
}
func (m minimalLocalClient) Rename(ctx context.Context, id, nn string, pa *storage.Pacer) error {
	return m.inner.Rename(ctx, id, nn, pa)
}
func (m minimalLocalClient) Move(ctx context.Context, id, td string, pa *storage.Pacer) error {
	return m.inner.Move(ctx, id, td, pa)
}
func (m minimalLocalClient) Delete(ctx context.Context, ids []string, pa *storage.Pacer, w string) error {
	return m.inner.Delete(ctx, ids, pa, w)
}

func setupTestEnv(t *testing.T) (*db.DB, *cover.Service, string, string) {
	t.Helper()
	dataDir := t.TempDir()
	libRoot := t.TempDir()
	d, err := db.Open(dataDir)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = libRoot
	cfg.Engine.OpDelayMinSec = 0
	cfg.Engine.OpDelayMaxSec = 0
	cfg.Artwork.Mode = config.ArtworkModeCloud
	cfg.Artwork.OverwritePolicy = config.OverwriteReplace
	cfg.Artwork.DownloadExtrafanart = true
	cfg.Artwork.DownloadTrailer = true
	cfg.Cover.Mode = config.CoverModeCloud
	if err := d.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	return d, cover.NewService(dataDir), dataDir, libRoot
}

func removeRootConfirmed(t *testing.T, ctx context.Context, svc *Service, rootID int64) error {
	t.Helper()
	prev, err := svc.PrepareRemoveRoot(ctx, rootID)
	if err != nil {
		return err
	}
	return svc.RemoveRootWithOptions(ctx, rootID, RemoveRootOptions{
		DeleteIndexItems:       true,
		DeleteFiles:            true,
		Confirm:                true,
		ConfirmStorageScope:    prev.ConfirmStorageScope,
		ConfirmRootPath:        prev.ConfirmRootPath,
		ConfirmManifestVersion: prev.ConfirmManifestVersion,
	})
}

func TestRootsIncrementalScanAndOfflineProtection(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	// Populate a work directory with video, movie.nfo (with unknown XML tag), artwork, extrafanart, trailer, subtitle.
	workDir := filepath.Join(libRoot, "Three", "SSIS-001")
	if err := os.MkdirAll(filepath.Join(workDir, "extrafanart"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(workDir, "SSIS-001-C.mp4"), []byte("video-bytes-123456"), 0o644)
	_ = os.WriteFile(filepath.Join(workDir, "SSIS-001.zh.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\n你好\n"), 0o644)
	_ = os.WriteFile(filepath.Join(workDir, "poster.jpg"), makeTestJPEG(600, 900, color.RGBA{200, 80, 80, 255}), 0o644)
	_ = os.WriteFile(filepath.Join(workDir, "thumb.jpg"), makeTestJPEG(1280, 720, color.RGBA{80, 200, 80, 255}), 0o644)
	_ = os.WriteFile(filepath.Join(workDir, "fanart.jpg"), makeTestJPEG(1280, 720, color.RGBA{80, 80, 200, 255}), 0o644)
	_ = os.WriteFile(filepath.Join(workDir, "extrafanart", "extrafanart-1.jpg"), makeTestJPEG(800, 600, color.RGBA{120, 120, 120, 255}), 0o644)
	_ = os.WriteFile(filepath.Join(workDir, "trailer.mp4"), makeFakeMP4(), 0o644)
	_ = os.WriteFile(filepath.Join(workDir, "movie.nfo"), []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<movie>
  <title>Initial Title</title>
  <originaltitle>Original JP</originaltitle>
  <num>SSIS-001</num>
  <year>2024</year>
  <actor><name>Alice</name></actor>
  <custom_keep attr="v1">PreserveMe</custom_keep>
</movie>`), 0o644)

	var offline atomic.Bool
	nowUnix := time.Unix(1700000000, 0)
	svc := New(d, covSvc, func(c config.AppConfig) (storage.Client, error) {
		lc, err := storage.NewLocalClient(libRoot)
		if err != nil {
			return nil, err
		}
		return &failingStorageClient{LocalClient: lc, offline: offline.Load()}, nil
	}, Options{
		DataDir: dataDir,
		Now:     func() time.Time { return nowUnix },
	})

	root, err := svc.AddRoot(ctx, RootInput{
		Name:       "Main Lib",
		CategoryID: "jav",
		Backend:    config.BackendLocal,
		RootPath:   libRoot,
	})
	if err != nil {
		t.Fatalf("AddRoot: %v", err)
	}
	if _, err := svc.UpdateRoot(ctx, root.ID, RootInput{Name: "Main Lib Updated"}); err != nil {
		t.Fatalf("UpdateRoot: %v", err)
	}

	// 1. Initial scan discovers item and all sidecar assets.
	scan1, err := svc.ScanRoot(ctx, root.ID)
	if err != nil {
		t.Fatalf("ScanRoot 1: %v", err)
	}
	if scan1.CreatedItems != 1 || scan1.TotalItems != 1 {
		t.Fatalf("unexpected scan1: %+v", scan1)
	}

	items, total, err := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if err != nil || total != 1 {
		t.Fatalf("ListItems: total=%d err=%v", total, err)
	}
	itemID := items[0].ID
	if items[0].ScanMeta.FirstSeenAt != 1700000000 || items[0].ScanMeta.LastScannedAt != 1700000000 || items[0].ScanMeta.SourceMtime == 0 {
		t.Fatalf("unexpected scan meta: %+v", items[0].ScanMeta)
	}

	// 2. Second scan at later time with unchanged files skips re-indexing and updates last_scanned_at.
	nowUnix = time.Unix(1700000500, 0)
	scan2, err := svc.ScanRoot(ctx, root.ID)
	if err != nil {
		t.Fatalf("ScanRoot 2: %v", err)
	}
	if scan2.SkippedUnchanged != 1 || scan2.CreatedItems != 0 || scan2.UpdatedItems != 0 {
		t.Fatalf("expected SkippedUnchanged=1, got %+v", scan2)
	}
	detail, err := svc.GetItemDetail(ctx, itemID)
	if err != nil {
		t.Fatalf("GetItemDetail: %v", err)
	}
	if detail.ScanMeta.FirstSeenAt != 1700000000 || detail.ScanMeta.LastScannedAt != 1700000500 {
		t.Fatalf("expected updated LastScannedAt, got %+v", detail.ScanMeta)
	}
	if len(detail.Assets) < 6 {
		t.Fatalf("expected all discovered assets (nfo/poster/thumb/fanart/extrafanart/trailer/subtitle), got %d", len(detail.Assets))
	}

	// 3. Offline mount returns ErrRootOffline, marks root offline, and NEVER wipes existing index!
	offline.Store(true)
	scan3, err := svc.ScanRoot(ctx, root.ID)
	if !errors.Is(err, ErrRootOffline) || !scan3.Offline {
		t.Fatalf("expected ErrRootOffline, got scan=%+v err=%v", scan3, err)
	}
	gotRoot, err := svc.GetRoot(ctx, root.ID)
	if err != nil || gotRoot.Status != "offline" {
		t.Fatalf("expected root status=offline, got %+v err=%v", gotRoot, err)
	}
	_, totalAfterOffline, err := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	if err != nil || totalAfterOffline != 1 {
		t.Fatalf("offline scan must not wipe existing index! total=%d err=%v", totalAfterOffline, err)
	}
	offline.Store(false)

	// 4. RemoveRoot safety: deleteFiles=true without confirm MUST fail; deleteFiles=false keeps disk files untouched.
	if err := svc.RemoveRoot(ctx, root.ID, true, false); !errors.Is(err, ErrConfirmRequired) {
		t.Fatalf("expected ErrConfirmRequired when deleteFiles=true without confirm, got %v", err)
	}
	if err := svc.RemoveRoot(ctx, root.ID, false, false); err != nil {
		t.Fatalf("RemoveRoot(deleteFiles=false): %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(workDir, "SSIS-001-C.mp4")); statErr != nil {
		t.Fatalf("RemoveRoot(deleteFiles=false) must NEVER delete files on disk: %v", statErr)
	}
	// Detached item still exists with root_id=0.
	detached, err := svc.GetItemDetail(ctx, itemID)
	if err != nil || detached.Item.RootID != 0 {
		t.Fatalf("expected detached item with root_id=0, got %+v err=%v", detached, err)
	}

	// 5. Re-add root, scan it, & test confirmed RemoveRoot(deleteFiles=true, confirm=true) deletes indexed content.
	root2, err := svc.AddRoot(ctx, RootInput{Name: "TempLib", CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanRoot(ctx, root2.ID); err != nil {
		t.Fatalf("ScanRoot(root2): %v", err)
	}
	if err := removeRootConfirmed(t, ctx, svc, root2.ID); err != nil {
		t.Fatalf("RemoveRoot(deleteFiles=true, confirm=true): %v", err)
	}
	if _, statErr := os.Stat(workDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected workDir removed on confirmed deleteFiles, statErr=%v", statErr)
	}
}

func TestMetaEditLocksNFOSyncAndRescrape(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	workDir := filepath.Join(libRoot, "SSIS-123")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(workDir, "SSIS-123.mp4"), []byte("video"), 0o644)
	_ = os.WriteFile(filepath.Join(workDir, "movie.nfo"), []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<movie>
  <title>Locked Custom Title</title>
  <originaltitle>JP Orig</originaltitle>
  <num>SSIS-123</num>
  <custom_extra foo="bar">KeepTag</custom_extra>
</movie>`), 0o644)

	// Local httptest server serving poster/fanart/trailer for rescrape.
	imgBytes := makeTestJPEG(1000, 1500, color.RGBA{220, 110, 60, 255})
	mp4Bytes := makeFakeMP4()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/poster.jpg", "/cover.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(imgBytes)
		case "/trailer.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(mp4Bytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dl := artwork.NewDownloader()
	hostPort := strings.TrimPrefix(srv.URL, "http://")
	dl.AllowHosts = []string{hostPort}

	svc := New(d, covSvc, nil, Options{
		DataDir:  dataDir,
		Images:   dl,
		Trailers: dl,
		ScraperFactory: func(cfg config.AppConfig) (*scraper.Engine, error) {
			eng, err := scraper.New(scraper.Config{
				ProviderPriority:       []string{"FAKE"},
				AllowPrivateImageHosts: true,
			})
			if err != nil {
				return nil, err
			}
			eng.Register(fakeScrapeProvider{
				name: "FAKE",
				movie: metadata.Movie{
					ID:            "ssis123",
					Number:        "SSIS-123",
					Title:         "New Scraped Title",
					OriginalTitle: "New JP Title",
					Summary:       "New Scraped Plot",
					Actors:        []string{"BobActor", "AliceActor"},
					Genres:        []string{"Drama"},
					Maker:         "S1",
					ReleaseDate:   "2025-01-10",
					PosterURL:     srv.URL + "/poster.jpg",
					CoverURL:      srv.URL + "/cover.jpg",
					TrailerURL:    srv.URL + "/trailer.mp4",
				},
			})
			return eng, nil
		},
	})

	root, _ := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	if _, err := svc.ScanRoot(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	items, _, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	itemID := items[0].ID

	// Lock "title" via UpdateItemMeta and set custom summary.
	newTitle := "Locked Custom Title"
	newSummary := "Hand-edited summary"
	detail, err := svc.UpdateItemMeta(ctx, itemID, ItemMetaUpdate{
		Title:      &newTitle,
		Summary:    &newSummary,
		LockFields: []string{"title"},
	})
	if err != nil {
		t.Fatalf("UpdateItemMeta: %v", err)
	}
	if !slices.Contains(detail.Item.LockedFields, "title") {
		t.Fatalf("expected title in LockedFields, got %v", detail.Item.LockedFields)
	}

	// RescrapeItem must preserve locked "title", update unlocked "summary"/"actors"/"maker", and keep unknown NFO tag!
	res, err := svc.RescrapeItem(ctx, itemID, RescrapeOptions{
		Providers:       []string{"FAKE"},
		ForceProviders:  true,
		OverwritePolicy: config.OverwriteReplace,
	})
	if err != nil {
		t.Fatalf("RescrapeItem: %v", err)
	}
	if res.Item.Item.Title != "Locked Custom Title" {
		t.Fatalf("locked title overwritten: got %q", res.Item.Item.Title)
	}
	if res.Item.Item.Summary != "New Scraped Plot" || res.Item.Item.Maker != "S1" {
		t.Fatalf("expected unlocked fields updated, got summary=%q maker=%q", res.Item.Item.Summary, res.Item.Item.Maker)
	}

	nfoView, err := svc.GetNFO(ctx, itemID)
	if err != nil {
		t.Fatalf("GetNFO: %v", err)
	}
	if !strings.Contains(nfoView.XML, "<custom_extra foo=\"bar\">KeepTag</custom_extra>") {
		t.Fatalf("unknown XML tag was lost after rescrape:\n%s", nfoView.XML)
	}
	if nfoView.Document.Title != "Locked Custom Title" {
		t.Fatalf("NFO title did not honor lock: %q", nfoView.Document.Title)
	}

	// SaveNFO syncs edited NFO back to media_items & actors.
	editedXML := strings.ReplaceAll(nfoView.XML, "<maker>S1</maker>", "<maker>EditedMaker</maker>")
	editedXML = strings.ReplaceAll(editedXML, "</movie>", "  <actor><name>NewNFOActor</name></actor>\n</movie>")
	saved, err := svc.SaveNFO(ctx, itemID, editedXML)
	if err != nil {
		t.Fatalf("SaveNFO: %v", err)
	}
	if saved.Item.Maker != "EditedMaker" || !slices.Contains(saved.Item.Actors, "NewNFOActor") {
		t.Fatalf("SaveNFO did not sync fields back to DB: maker=%q actors=%v", saved.Item.Maker, saved.Item.Actors)
	}

	// BatchRescrape works cleanly.
	batchRes, err := svc.BatchRescrape(ctx, []int64{itemID}, RescrapeOptions{Providers: []string{"FAKE"}, ForceProviders: true})
	if err != nil || batchRes.Succeeded != 1 || batchRes.Failed != 0 {
		t.Fatalf("BatchRescrape: %+v err=%v", batchRes, err)
	}
}

func TestProbeItemAndLTXEvidence(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	workDir := filepath.Join(libRoot, "SSIS-200")
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.WriteFile(filepath.Join(workDir, "SSIS-200.mp4"), []byte("video"), 0o644)

	var currentProbe *cover.MediaProbeInfo
	svc := New(d, covSvc, nil, Options{
		DataDir: dataDir,
		Prober: fakeProber{fn: func(_ *storage.DownloadSource) (*cover.MediaProbeInfo, error) {
			return currentProbe, nil
		}},
	})
	root, _ := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	_, _ = svc.ScanRoot(ctx, root.ID)
	items, _, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	itemID := items[0].ID

	// 1. Insufficient evidence -> LTXQualityTier MUST be "unknown"
	currentProbe = &cover.MediaProbeInfo{Width: 3840, Height: 2160, Codec: "hevc"} // missing duration & bitrate
	pr1, err := svc.ProbeItem(ctx, itemID)
	if err != nil {
		t.Fatalf("ProbeItem 1: %v", err)
	}
	if pr1.QualityTier != "4K" || pr1.LTXQualityTier != "unknown" {
		t.Fatalf("expected QualityTier=4K and LTXQualityTier=unknown, got %+v", pr1)
	}

	// 2. Full evidence 4K HEVC -> LTXQualityTier = "4K"
	currentProbe = &cover.MediaProbeInfo{Width: 3840, Height: 2160, Codec: "hevc", Bitrate: 18_000_000, Duration: 3600}
	pr2, err := svc.ProbeItem(ctx, itemID)
	if err != nil {
		t.Fatalf("ProbeItem 2: %v", err)
	}
	if pr2.QualityTier != "4K" || pr2.LTXQualityTier != "4K" {
		t.Fatalf("expected 4K/4K, got %+v", pr2)
	}

	// 3. BatchProbe
	bp, err := svc.BatchProbe(ctx, []int64{itemID})
	if err != nil || bp.Succeeded != 1 {
		t.Fatalf("BatchProbe: %+v err=%v", bp, err)
	}
}

func TestArtworkCropWatermarkUploadAndReorganize(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	workDir := filepath.Join(libRoot, "OldDir")
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.WriteFile(filepath.Join(workDir, "IPX-777.mp4"), []byte("video"), 0o644)

	svc := New(d, covSvc, nil, Options{DataDir: dataDir})
	root, _ := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	_, _ = svc.ScanRoot(ctx, root.ID)
	items, _, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	itemID := items[0].ID

	// Upload fanart + poster
	if _, err := svc.UploadArtwork(ctx, itemID, "fanart", makeTestJPEG(1200, 800, color.RGBA{40, 120, 200, 255})); err != nil {
		t.Fatalf("UploadArtwork fanart: %v", err)
	}
	if _, err := svc.UploadArtwork(ctx, itemID, "poster", makeTestJPEG(600, 900, color.RGBA{200, 60, 60, 255})); err != nil {
		t.Fatalf("UploadArtwork poster: %v", err)
	}

	// ManualCropPoster re-renders poster + thumb + cache
	cropRes, err := svc.ManualCropPoster(ctx, itemID, 500, 50, 500, 750)
	if err != nil {
		t.Fatalf("ManualCropPoster: %v", err)
	}
	if cropRes.CacheFile == "" {
		t.Fatal("expected non-empty CacheFile after ManualCropPoster")
	}
	if _, _, err := svc.GetArtworkBytes(ctx, itemID, "thumb"); err != nil {
		t.Fatalf("expected thumb.jpg created by ManualCropPoster: %v", err)
	}

	// ApplyWatermarks updates poster & thumb
	wmRes, err := svc.ApplyWatermarks(ctx, itemID, []string{"4K", "SUB"}, artwork.PosTopRight, artwork.StylePill)
	if err != nil {
		t.Fatalf("ApplyWatermarks: %v", err)
	}
	if len(wmRes.Delivered) == 0 {
		t.Fatal("expected watermarked poster delivered")
	}

	// Set item metadata and ReorganizeItem (move)
	num := "IPX-777"
	title := "Sample Movie"
	actors := []string{"Momo"}
	_, err = svc.UpdateItemMeta(ctx, itemID, ItemMetaUpdate{Number: &num, Title: &title, Actors: &actors})
	if err != nil {
		t.Fatal(err)
	}
	reorg, err := svc.ReorganizeItem(ctx, itemID, ReorganizeOptions{
		Mode:         config.OrganizeModeMove,
		DirTemplate:  "{actor}/{number} {title}",
		FileTemplate: "{number}",
	})
	if err != nil {
		t.Fatalf("ReorganizeItem: %v", err)
	}
	if !strings.HasSuffix(filepath.ToSlash(reorg.NewDir), "/Momo/IPX-777 Sample Movie") {
		t.Fatalf("unexpected NewDir: %q", reorg.NewDir)
	}
	if _, err := os.Stat(filepath.Join(libRoot, "Momo", "IPX-777 Sample Movie", "IPX-777.mp4")); err != nil {
		t.Fatalf("expected video moved to new path: %v", err)
	}
	for _, name := range []string{"poster.jpg", "thumb.jpg", "fanart.jpg"} {
		if _, err := os.Stat(filepath.Join(libRoot, "Momo", "IPX-777 Sample Movie", name)); err != nil {
			t.Fatalf("artwork not moved: %v", err)
		}
		if _, err := os.Stat(filepath.Join(workDir, name)); !os.IsNotExist(err) {
			t.Fatalf("artwork left behind: %s (%v)", name, err)
		}
	}

	// Unsupported mode check (e.g. hardlink on a client without FileLinkClient)
	svcMin := New(d, covSvc, func(c config.AppConfig) (storage.Client, error) {
		lc, _ := storage.NewLocalClient(libRoot)
		return minimalLocalClient{inner: lc}, nil
	}, Options{DataDir: dataDir})
	if _, err := svcMin.ReorganizeItem(ctx, itemID, ReorganizeOptions{Mode: config.OrganizeModeHardlink}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for hardlink on non-link backend, got %v", err)
	}
}

func TestSubtitlesPreviewEditSearchDownloadAndPlayback(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	workDir := filepath.Join(libRoot, "ABP-100")
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.WriteFile(filepath.Join(workDir, "ABP-100.mp4"), []byte("video"), 0o644)
	_ = os.WriteFile(filepath.Join(workDir, "trailer.mp4"), makeFakeMP4(), 0o644)

	// Write GBK-encoded subtitle file to verify UTF-8/16/GBK safe decoding!
	gbkBytes, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("1\r\n00:00:01,000 --> 00:00:03,000\r\n中文字幕测试\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(workDir, "ABP-100.zh.srt"), gbkBytes, 0o644)

	// Offline HTTP server for custom online subtitle provider.
	subSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"id":"sub1","title":"ABP-100","lang":"zh-Hans","filename":"ABP-100.zh-Hans.srt","url":"/dl/sub1.srt","downloads":50}]`))
		case "/dl/sub1.srt":
			_, _ = w.Write([]byte("1\n00:00:01,000 --> 00:00:02,000\n在线下载字幕\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer subSrv.Close()

	svc := New(d, covSvc, nil, Options{
		DataDir: dataDir,
		SubtitleRegistry: func(cfg config.AppConfig) *subtitle.Registry {
			reg := subtitle.NewRegistry()
			cp := subtitle.NewCustomProvider("testsub", subSrv.URL+"/search?q={number}")
			cp.BaseURL = subSrv.URL
			reg.Register(cp)
			return reg
		},
	})
	root, _ := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	_, _ = svc.ScanRoot(ctx, root.ID)
	items, _, _ := svc.ListItems(ctx, db.MediaFilter{RootID: root.ID})
	itemID := items[0].ID

	subs, err := svc.ListSubtitles(ctx, itemID)
	if err != nil || len(subs) != 1 {
		t.Fatalf("ListSubtitles: len=%d err=%v", len(subs), err)
	}
	prev, err := svc.ReadSubtitlePreview(ctx, itemID, subs[0].ID, 50)
	if err != nil {
		t.Fatalf("ReadSubtitlePreview: %v", err)
	}
	if prev.Encoding != subtitle.EncGBK || !strings.Contains(prev.Text, "中文字幕测试") {
		t.Fatalf("expected GBK decode, got %+v", prev)
	}

	// Edit subtitle and verify UTF-8 saved.
	if _, err := svc.SaveSubtitleEdit(ctx, itemID, subs[0].ID, "1\n00:00:01,000 --> 00:00:04,000\n已编辑字幕\n"); err != nil {
		t.Fatalf("SaveSubtitleEdit: %v", err)
	}
	prev2, err := svc.ReadSubtitlePreview(ctx, itemID, subs[0].ID, 50)
	if err != nil || prev2.Encoding != subtitle.EncUTF8 || !strings.Contains(prev2.Text, "已编辑字幕") {
		t.Fatalf("expected UTF-8 edited subtitle, got %+v err=%v", prev2, err)
	}

	// Search & Download online subtitle.
	foundSubs, warns, err := svc.SearchOnlineSubtitles(ctx, itemID, SubtitleSearchQuery{Number: "ABP-100"})
	if err != nil || len(foundSubs) != 1 {
		t.Fatalf("SearchOnlineSubtitles: len=%d warns=%v err=%v", len(foundSubs), warns, err)
	}
	dlSub, err := svc.DownloadSubtitle(ctx, itemID, foundSubs[0], SubtitleDownloadOptions{})
	if err != nil {
		t.Fatalf("DownloadSubtitle: %v", err)
	}
	if !strings.Contains(dlSub.FileName, "ABP-100") {
		t.Fatalf("unexpected downloaded subtitle name: %q", dlSub.FileName)
	}

	// Playback stream resolution (feature + trailer + transcode FFmpeg args).
	feat, err := svc.ResolveStream(ctx, itemID, "feature", true)
	if err != nil || feat.DownloadSource == nil || feat.DownloadSource.LocalPath == "" || len(feat.FFmpegArgs) == 0 {
		t.Fatalf("ResolveStream feature: %+v err=%v", feat, err)
	}
	trStream, err := svc.ResolveStream(ctx, itemID, "trailer", false)
	if err != nil || trStream.AssetKind != "trailer" || trStream.DownloadSource == nil {
		t.Fatalf("ResolveStream trailer: %+v err=%v", trStream, err)
	}
	if _, err := BuildFFmpegPipeArgs(&storage.DownloadSource{URL: "file:///etc/passwd"}, false, 0); err == nil {
		t.Fatal("expected unsafe URL scheme rejected")
	}
}

func TestBackfillSummaryRunAndRetryFailedStepsOnly(t *testing.T) {
	ctx := context.Background()
	d, covSvc, dataDir, libRoot := setupTestEnv(t)

	workDir := filepath.Join(libRoot, "SSIS-500")
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.WriteFile(filepath.Join(workDir, "SSIS-500.mp4"), []byte("video"), 0o644)

	var trailerFails atomic.Bool
	trailerFails.Store(true)
	var posterHits atomic.Int32
	imgBytes := makeTestJPEG(800, 1200, color.RGBA{180, 90, 90, 255})
	mp4Bytes := makeFakeMP4()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/poster.jpg":
			posterHits.Add(1)
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(imgBytes)
		case "/trailer.mp4":
			if trailerFails.Load() {
				http.Error(w, "temporary trailer error", http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(mp4Bytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dl := artwork.NewDownloader()
	dl.AllowHosts = []string{strings.TrimPrefix(srv.URL, "http://")}

	svc := New(d, covSvc, nil, Options{
		DataDir:  dataDir,
		Images:   dl,
		Trailers: dl,
		ScraperFactory: func(cfg config.AppConfig) (*scraper.Engine, error) {
			eng, err := scraper.New(scraper.Config{ProviderPriority: []string{"FAKE"}})
			if err != nil {
				return nil, err
			}
			eng.Register(fakeScrapeProvider{
				name: "FAKE",
				movie: metadata.Movie{
					ID:         "ssis500",
					Number:     "SSIS-500",
					Title:      "Backfill Movie",
					PosterURL:  srv.URL + "/poster.jpg",
					CoverURL:   srv.URL + "/poster.jpg",
					TrailerURL: srv.URL + "/trailer.mp4",
				},
			})
			return eng, nil
		},
	})

	root, _ := svc.AddRoot(ctx, RootInput{CategoryID: "jav", Backend: config.BackendLocal, RootPath: libRoot})
	_, _ = svc.ScanRoot(ctx, root.ID)

	sum, err := svc.GetBackfillSummary(ctx, root.ID, "jav")
	if err != nil || sum.TotalItems != 1 || sum.MissingByKind["poster"] != 1 || sum.MissingByKind["trailer"] != 1 {
		t.Fatalf("unexpected GetBackfillSummary: %+v err=%v", sum, err)
	}

	// RunBackfill: poster & nfo succeed, trailer fails -> job status partial_assets!
	runRes, err := svc.RunBackfill(ctx, BackfillOptions{
		RootID: root.ID,
		Kinds:  []string{"poster", "nfo", "trailer"},
	})
	if err != nil || len(runRes.Jobs) != 1 {
		t.Fatalf("RunBackfill: %+v err=%v", runRes, err)
	}
	job := runRes.Jobs[0]
	if job.Status != "partial_assets" || job.FailedStep != "trailer" {
		t.Fatalf("expected partial_assets with failed_step=trailer, got %+v", job)
	}
	hitsBeforeRetry := posterHits.Load()

	// Fix trailer endpoint and RetryJob: MUST retry ONLY trailer without re-downloading poster!
	trailerFails.Store(false)
	retried, err := svc.RetryJob(ctx, job.ID)
	if err != nil {
		t.Fatalf("RetryJob: %v", err)
	}
	if retried.Status != "done" || retried.FailedStep != "" || retried.Attempts != 2 {
		t.Fatalf("expected done after RetryJob, got %+v", retried)
	}
	if posterHits.Load() != hitsBeforeRetry {
		t.Fatalf("RetryJob re-executed completed poster step! before=%d after=%d", hitsBeforeRetry, posterHits.Load())
	}
}
