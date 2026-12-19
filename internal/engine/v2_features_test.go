package engine

import (
	"bytes"
	"context"
	"errors"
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
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/nfo"
	"github.com/Agonie0v0/kurakeep/internal/replacement"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

// mockAssetProvider wraps mockScraperProvider with URLProvider support for direct URL scraping tests.
type mockURLScraperProvider struct {
	mockScraperProvider
	matchURL func(raw string) (string, bool)
}

func (p *mockURLScraperProvider) MatchURL(raw string) (string, bool) {
	if p.matchURL == nil {
		return "", false
	}
	return p.matchURL(raw)
}

type mockSubtitleSource struct {
	name    string
	results []subtitle.Result
	content []byte
	fname   string
	err     error
}

func (m *mockSubtitleSource) Name() string { return m.name }
func (m *mockSubtitleSource) Search(context.Context, subtitle.Query) ([]subtitle.Result, error) {
	if m.err != nil {
		return nil, m.err
	}
	return m.results, nil
}
func (m *mockSubtitleSource) Download(context.Context, subtitle.Result) ([]byte, string, error) {
	if m.err != nil {
		return nil, "", m.err
	}
	return m.content, m.fname, nil
}

// mockLinkCopyStorage wraps mockStorage with FileCopyClient + FileLinkClient + FileReplaceClient capabilities.
type mockLinkCopyStorage struct {
	*mockStorage
	copyCalls    []string
	linkCalls    []string
	replaceCalls []string
	failOnUpload map[string]error
}

func newMockLinkCopyStorage(backend string) *mockLinkCopyStorage {
	return &mockLinkCopyStorage{
		mockStorage:  newMockStorage(backend),
		failOnUpload: make(map[string]error),
	}
}

func (m *mockLinkCopyStorage) CopyFile(ctx context.Context, srcFileID, dstDirID, newName string, pacer *storage.Pacer) (string, error) {
	if pacer != nil && pacer.DryRun {
		return srcFileID, nil
	}
	m.mu.Lock()
	src, ok := m.nodes[srcFileID]
	if !ok || src.isDir {
		m.mu.Unlock()
		return "", os.ErrNotExist
	}
	var data []byte
	if m.blobs != nil {
		data = slices.Clone(m.blobs[srcFileID])
	}
	size := src.size
	mtime := src.mtime
	m.mu.Unlock()
	name := firstNonEmpty(strings.TrimSpace(newName), src.name)
	id := m.addFile(dstDirID, name, size, mtime)
	if len(data) > 0 {
		m.mu.Lock()
		if m.blobs == nil {
			m.blobs = make(map[string][]byte)
		}
		m.blobs[id] = data
		m.mu.Unlock()
	}
	m.copyCalls = append(m.copyCalls, srcFileID+"->"+id)
	return id, nil
}

func (m *mockLinkCopyStorage) LinkFile(ctx context.Context, srcFileID, dstDirID, newName string, mode storage.LinkMode, pacer *storage.Pacer) (string, error) {
	if pacer != nil && pacer.DryRun {
		return srcFileID, nil
	}
	id, err := m.CopyFile(ctx, srcFileID, dstDirID, newName, pacer)
	if err != nil {
		return "", err
	}
	m.linkCalls = append(m.linkCalls, string(mode)+":"+srcFileID+"->"+id)
	return id, nil
}

func (m *mockLinkCopyStorage) UploadFile(ctx context.Context, parentID, name string, data []byte, pacer *storage.Pacer) (string, error) {
	if err := m.failOnUpload[strings.ToLower(name)]; err != nil {
		return "", err
	}
	return m.mockStorage.UploadFile(ctx, parentID, name, data, pacer)
}

func (m *mockLinkCopyStorage) ReplaceFile(ctx context.Context, parentID, name string, data []byte, policy storage.OverwritePolicy, pacer *storage.Pacer) (storage.ReplaceResult, error) {
	if err := m.failOnUpload[strings.ToLower(name)]; err != nil {
		return storage.ReplaceResult{}, err
	}
	id, err := m.mockStorage.UploadFile(ctx, parentID, name, data, pacer)
	if err != nil {
		return storage.ReplaceResult{}, err
	}
	m.replaceCalls = append(m.replaceCalls, parentID+"/"+name+":"+string(policy))
	return storage.ReplaceResult{ID: id, Action: storage.ReplaceActionReplaced}, nil
}

func TestV2SystemStatusAndNewScraperEngine(t *testing.T) {
	var hits atomic.Int32
	avSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch {
		case r.URL.Path == "/works":
			_, _ = w.Write([]byte(`<html><head><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"works":[{"work_id":"ssis001","number":"SSIS-001","title":"日本語AVBASE"}]}}}</script></head></html>`))
		case strings.HasPrefix(r.URL.Path, "/works/"):
			_, _ = w.Write([]byte(`<html><head><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"work":{"work_id":"ssis001","number":"SSIS-001","title":"日本語AVBASE","casts":[{"name":"三上悠亜"}],"min_date":"2024-03-01"}}}}</script></head></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer avSrv.Close()

	trSrv := newMockTranslatorServer(t)

	database := newTestDB(t)
	cfg := config.DefaultConfig()
	cfg.JavLibrary = "/library/jav"
	cfg.CnLibrary = "/library/cn"
	cfg.Scraper.Enabled = true
	cfg.Scraper.CacheTTLHours = 24
	cfg.Scraper.ProviderPriority = []string{"AVBASE"}
	cfg.Scraper.Providers = map[string]config.ProviderConfig{
		"AVBASE": {Enabled: true, BaseURL: avSrv.URL},
	}
	for _, name := range providers.Names() {
		up := strings.ToUpper(name)
		if up != "AVBASE" {
			cfg.Scraper.Providers[up] = config.ProviderConfig{Enabled: false}
		}
	}
	cfg.Translator = config.TranslatorConfig{
		Enabled:          true,
		Provider:         "deeplx",
		BaseURL:          trSrv.URL,
		TargetLang:       "zh-CN",
		TranslateTitle:   true,
		TranslateSummary: true,
		TimeoutSec:       5,
		PreserveActors:   true,
	}
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub())
	st := eng.Status()
	if !st.ScraperEnabled || st.ProvidersCount != 1 {
		t.Fatalf("unexpected SystemStatus: %+v", st)
	}

	// Verify real NewScraperEngine builds wired scraper + db scrape_cache + translator.
	results, err := eng.TestSandbox(context.Background(), []string{"SSIS-001.mp4"}, "mixed", true)
	if err != nil {
		t.Fatalf("TestSandbox error = %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 sandbox result, got %d", len(results))
	}
	sb := results[0]
	if sb.Number != "SSIS-001" || sb.OriginalTitle != "日本語AVBASE" || sb.TranslatedTitle != "日本語AVBASE-译" {
		t.Fatalf("unexpected sandbox translation fields: %+v", sb)
	}
	if sb.Movie == nil || sb.Movie.Provider != "AVBASE" || len(sb.FieldTraces) == 0 || len(sb.ProviderTraces) == 0 {
		t.Fatalf("expected populated Movie + traces in SandboxResultItem, got %+v", sb)
	}
	firstHits := hits.Load()
	if firstHits == 0 {
		t.Fatalf("expected HTTP hits on AVBASE server during first live scrape")
	}

	// Second call must hit SQLite scrape_cache without hitting AVBASE HTTP server again.
	results2, err := eng.TestSandbox(context.Background(), []string{"SSIS-001.mp4"}, "mixed", true)
	if err != nil {
		t.Fatalf("second TestSandbox error = %v", err)
	}
	if hits.Load() != firstHits || results2[0].TranslatedTitle != "日本語AVBASE-译" {
		t.Fatalf("expected scrape_cache hit (hits before=%d after=%d)", firstHits, hits.Load())
	}
}

func TestV2ScrapeFullArtworkWatermarkNFOModesAndCache(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	// Serve deterministic HD poster (1200x900), fanart (1600x900), extrafanart (800x450), and trailer bytes.
	hdPoster := makeEngineTestJPEG(t, 1200, 900)
	fanart := makeEngineTestJPEG(t, 1600, 900)
	extra1 := makeEngineTestJPEG(t, 800, 450)
	trailerBytes := []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isomFAKE-MP4-TRAILER-STREAM")

	artSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/poster-hd.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(hdPoster)
		case "/fanart.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(fanart)
		case "/extra-1.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(extra1)
		case "/trailer.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(trailerBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer artSrv.Close()

	scraperFactory := func(c config.AppConfig) (*scraper.Engine, error) {
		sc, err := scraper.New(scraper.Config{
			ProviderPriority: []string{"FANZA"},
			MaxSources:       1,
			FastWinGrace:     50 * time.Millisecond,
			Providers:        disabledBuiltinProviderMap("FANZA"),
		})
		if err != nil {
			return nil, err
		}
		sc.Register(&mockScraperProvider{
			name: "FANZA",
			search: func(context.Context, providers.Query) ([]metadata.SearchCandidate, error) {
				return []metadata.SearchCandidate{{ID: "ssis001", Number: "SSIS-001", Provider: "FANZA", Title: "Full Asset Movie", Score: 9.8}}, nil
			},
			movie: func(context.Context, string) (*metadata.Movie, error) {
				return &metadata.Movie{
					ID:          "ssis001",
					Number:      "SSIS-001",
					Title:       "New Overwritten Title",
					Provider:    "FANZA",
					Summary:     "Detailed plot text",
					Actors:      []string{"三上悠亜"},
					Maker:       "S1 NO.1 STYLE",
					ReleaseDate: "2024-06-01",
					Runtime:     120,
					Score:       9.1,
					HDPosterURL: artSrv.URL + "/poster-hd.jpg",
					BigCoverURL: artSrv.URL + "/fanart.jpg",
					ExtraFanart: []string{artSrv.URL + "/extra-1.jpg"},
					TrailerURL:  artSrv.URL + "/trailer.mp4",
				}, nil
			},
		})
		return sc, nil
	}

	dl := artwork.NewDownloader()
	dl.AllowHosts = []string{"127.0.0.1"}

	subReg := subtitle.NewRegistry()
	subReg.Register(&mockSubtitleSource{
		name:    "opensubtitles",
		results: []subtitle.Result{{Provider: "opensubtitles", ID: "sub1", Lang: "zh-Hans", Filename: "SSIS-001.zh.srt", Score: 10}},
		content: []byte("1\n00:00:01,000 --> 00:00:02,000\n中文字幕\n"),
		fname:   "SSIS-001.zh.srt",
	})

	database := newTestDB(t)
	ms := newMockLinkCopyStorage(config.Backend115)
	javInbox := ms.ensurePath("/inbox/jav")
	javLib := ms.ensurePath("/library/jav")
	metaRoot := filepath.Join(t.TempDir(), "metadata")

	// Pre-populate existing local movie.nfo with locked <title> and unknown custom tag to test MergeMovieNFO + OverwritePolicy=overwrite.
	existingTargetLocal := filepath.Join(metaRoot, "三上悠亜", "SSIS-001 New Overwritten Title")
	if err := os.MkdirAll(existingTargetLocal, 0o755); err != nil {
		t.Fatal(err)
	}
	existingNFO := `<?xml version="1.0" encoding="utf-8"?>
<movie>
  <title>Locked Custom Title</title>
  <lockdata>true</lockdata>
  <my_custom_tag>preserve-unknown</my_custom_tag>
</movie>`
	if err := os.WriteFile(filepath.Join(existingTargetLocal, "movie.nfo"), []byte(existingNFO), 0o644); err != nil {
		t.Fatal(err)
	}
	// Pre-populate cloud poster.jpg to verify FileReplaceClient.ReplaceFile is invoked under OverwriteOverwrite.
	preActorDir := ms.addDir(javLib, "三上悠亜", settledMtime)
	preMovieDir := ms.addDir(preActorDir, "SSIS-001 New Overwritten Title", settledMtime)
	ms.addFile(preMovieDir, "poster.jpg", 12, settledMtime)

	srcDir := ms.addDir(javInbox, "SSIS-001-4K-UC", settledMtime)
	ms.addFile(srcDir, "SSIS-001-4K-UC.mp4", 300<<20, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.Backend115
	cfg.Cookies115 = "UID=1_a_2;CID=c;SEID=s"
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = "/library/jav"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Artwork = config.ArtworkConfig{
		Enabled:             true,
		Mode:                config.ArtworkModeBoth,
		MetadataRoot:        metaRoot,
		OverwritePolicy:     config.OverwriteReplace,
		DownloadPoster:      true,
		DownloadThumb:       true,
		DownloadFanart:      true,
		DownloadExtrafanart: true,
		MaxExtrafanart:      4,
		DownloadTrailer:     true,
		PreferHDPoster:      true,
		SmartFaceCrop:       true,
		GenerateNFO:         true,
		WatermarkEnabled:    true,
		WatermarkPosition:   config.WatermarkPosTopRight,
		WatermarkStyle:      config.WatermarkStylePill,
		WatermarkBadges:     []string{"4K", "SUB", "UC"},
	}
	cfg.Subtitle = config.SubtitleConfig{
		Enabled:         true,
		MatchLocal:      true,
		OnlineEnabled:   true,
		OnlineProviders: []string{"opensubtitles"},
		PreferredLangs:  []string{"zh-Hans"},
		AutoBackfill:    true,
	}
	cfg.Engine.DryRun = false
	cfg.Engine.SettleMinutes = 10
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithScraperFactory(scraperFactory),
		WithArtworkDownloader(dl),
		WithSubtitleRegistry(subReg),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	rec, err := eng.RunOnce(context.Background(), nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.JavCount != 1 {
		t.Fatalf("expected JavCount=1, got %+v", rec)
	}

	// Verify cloud files delivered (including extrafanart, trailer, online subtitle, artwork, NFO).
	cloudFiles := testNames(ms.listChildrenByPath("/library/jav/三上悠亜/SSIS-001 New Overwritten Title"))
	for _, want := range []string{"poster.jpg", "thumb.jpg", "fanart.jpg", "movie.nfo", "trailer.mp4", "extrafanart"} {
		if !slices.Contains(cloudFiles, want) {
			t.Errorf("cloud target missing %q in %v", want, cloudFiles)
		}
	}
	hasSub := false
	for _, f := range cloudFiles {
		if strings.HasSuffix(f, ".srt") {
			hasSub = true
		}
	}
	if !hasSub {
		t.Errorf("expected online subtitle delivered in cloud target: %v", cloudFiles)
	}
	extraFiles := testNames(ms.listChildrenByPath("/library/jav/三上悠亜/SSIS-001 New Overwritten Title/extrafanart"))
	if !slices.Equal(extraFiles, []string{"extrafanart-1.jpg"}) {
		t.Errorf("cloud extrafanart = %v, want [extrafanart-1.jpg]", extraFiles)
	}
	if len(ms.replaceCalls) == 0 {
		t.Errorf("expected FileReplaceClient.ReplaceFile used on 115 overwrite")
	}

	// Verify local metadata_dir/both artifacts and preserved locked/unknown NFO tags.
	for _, rel := range []string{"poster.jpg", "thumb.jpg", "fanart.jpg", "movie.nfo", "trailer.mp4", filepath.Join("extrafanart", "extrafanart-1.jpg")} {
		if _, err := os.Stat(filepath.Join(existingTargetLocal, rel)); err != nil {
			t.Errorf("missing local metadata artifact %s: %v", rel, err)
		}
	}
	nfoRaw, err := os.ReadFile(filepath.Join(existingTargetLocal, "movie.nfo"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := nfo.Parse(nfoRaw)
	if err != nil {
		t.Fatalf("nfo.Parse error = %v", err)
	}
	if doc.Title != "Locked Custom Title" {
		t.Errorf("locked NFO title overwritten: got %q", doc.Title)
	}
	if !strings.Contains(string(nfoRaw), "<my_custom_tag>preserve-unknown</my_custom_tag>") {
		t.Errorf("unknown NFO XML tag was lost:\n%s", string(nfoRaw))
	}

	// Verify SaveCache poster saved for WebUI preview.
	hist, _, err := database.QueryHistory(context.Background(), db.HistoryFilter{PageSize: 10})
	if err != nil || len(hist) == 0 {
		t.Fatalf("QueryHistory = %v, len=%d", err, len(hist))
	}
	cachedImg, err := eng.GetHistoryCoverBytes(context.Background(), hist[0].ID)
	if err != nil || len(cachedImg) == 0 {
		t.Errorf("GetHistoryCoverBytes = (%d bytes, %v)", len(cachedImg), err)
	}
	if _, decErr := jpeg.Decode(bytes.NewReader(cachedImg)); decErr != nil {
		t.Errorf("cached poster invalid JPEG: %v", decErr)
	}

	// Verify scrape_jobs marked done.
	jobs, err := eng.ListScrapeJobs(context.Background(), "done", 10)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("expected 1 done scrape job, got %+v (err=%v)", jobs, err)
	}
}

func TestV2MultiWorkSplittingAndUnknownFileProtection(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	database := newTestDB(t)
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)
	ms := newMockStorage(config.BackendCD2)

	mixed := ms.ensurePath("/dl")
	javInbox := ms.ensurePath("/dl/jav")
	ms.ensurePath("/media/jav")

	// Case 1: Multi-work folder containing SSIS-001 (with sub) + HEYZO-3120 + junk + protected zip.
	pack := ms.addDir(mixed, "合集包_SSIS-001_HEYZO-3120", settledMtime)
	ms.addFile(pack, "SSIS-001.mp4", 300<<20, settledMtime)
	ms.addFile(pack, "SSIS-001.zh.srt", 2048, settledMtime)
	ms.addFile(pack, "HEYZO-3120.mp4", 300<<20, settledMtime)
	ms.addFile(pack, "readme.txt", 128, settledMtime)
	ms.addFile(pack, "promo.url", 128, settledMtime)
	protectedZip := ms.addFile(pack, "bonus.zip", 1024*1024, settledMtime)

	// Case 2: Single work in jav_inbox with an unmatched stray qualifying video -> ProtectUnknownFiles triggers review without splitting or deleting.
	conflictDir := ms.addDir(javInbox, "SSIS-001-冲突", settledMtime)
	ms.addFile(conflictDir, "SSIS-001.mp4", 300<<20, settledMtime)
	strayVid := ms.addFile(conflictDir, "stray_unmatched.mp4", 200<<20, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Cd2Address = "127.0.0.1:19798"
	cfg.Cd2Token = "tok"
	cfg.MixedInbox = "/dl"
	cfg.JavInbox = "/dl/jav"
	cfg.JavLibrary = "/media/jav"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Engine.DryRun = false
	cfg.Engine.SettleMinutes = 10
	cfg.Engine.ProtectUnknownFiles = true
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig error = %v", err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)

	rec, err := eng.RunOnce(context.Background(), nil, "manual")
	if err != nil {
		t.Fatalf("RunOnce error = %v", err)
	}
	if rec.JavCount != 2 || rec.ReviewCount != 1 {
		t.Fatalf("expected JavCount=2 ReviewCount=1, got %+v", rec)
	}
	if !ms.exists(protectedZip) || !ms.exists(strayVid) || !ms.exists("/dl/合集包_SSIS-001_HEYZO-3120/readme.txt") {
		t.Fatalf("unknown non-junk bonus.zip, readme.txt and stray_unmatched.mp4 must be protected and never deleted")
	}
	if ms.exists("/dl/合集包_SSIS-001_HEYZO-3120/promo.url") {
		t.Fatalf("known junk promo.url should be cleaned")
	}
	if got := testNames(ms.listChildrenByPath("/media/jav/三上悠亚/SSIS-001 日本語タイトル")); len(got) != 2 {
		t.Fatalf("expected SSIS-001 split video + sub in target dir, got %v", got)
	}
	if got := testNames(ms.listChildrenByPath("/media/jav/无码女优/HEYZO-3120 無修正作品")); !slices.Equal(got, []string{"HEYZO-3120.mp4"}) {
		t.Fatalf("expected HEYZO-3120 split work in target dir, got %v", got)
	}
}

func TestV2AllSixOrganizeModesAndUnsupportedLinkError(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	// 1. Dispatch verification across all 6 modes on mock capability client.
	for _, mode := range []string{
		config.OrganizeModeMove,
		config.OrganizeModeCopy,
		config.OrganizeModeHardlink,
		config.OrganizeModeSymlink,
		config.OrganizeModeInplace,
		config.OrganizeModeReorganize,
	} {
		t.Run("dispatch_"+mode, func(t *testing.T) {
			database := newTestDB(t)
			ms := newMockLinkCopyStorage(config.BackendCD2)
			inbox := ms.ensurePath("/dl/jav")
			ms.ensurePath("/media/jav")

			srcDir := ms.addDir(inbox, "SSIS-001", settledMtime)
			srcVid := ms.addFile(srcDir, "raw.mp4", 200<<20, settledMtime)

			cfg := config.DefaultConfig()
			cfg.Backend = config.BackendCD2
			cfg.Cd2Address = "127.0.0.1:19798"
			cfg.Cd2Token = "tok"
			cfg.JavInbox = "/dl/jav"
			cfg.JavLibrary = "/media/jav"
			cfg.Scraper.Enabled = true
			cfg.Translator.Enabled = false
			cfg.Artwork.Enabled = false
			cfg.Artwork.GenerateNFO = false
			cfg.Engine.DryRun = false
			cfg.Engine.SettleMinutes = 10
			for i := range cfg.Categories {
				if cfg.Categories[i].ID == "jav" {
					cfg.Categories[i].OrganizeMode = mode
				}
			}
			if err := database.SaveConfig(context.Background(), cfg); err != nil {
				t.Fatal(err)
			}

			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
				WithScraperFactory(scraperFactory),
				WithNowFunc(func() time.Time { return now }),
				WithOpDelayOverride(0, 0),
			)
			rec, err := eng.RunOnce(context.Background(), nil, "manual")
			if err != nil {
				t.Fatalf("RunOnce(%s) error = %v", mode, err)
			}
			if rec.JavCount != 1 {
				t.Fatalf("RunOnce(%s) unexpected rec=%+v", mode, rec)
			}
			switch mode {
			case config.OrganizeModeCopy:
				if len(ms.copyCalls) != 1 || !ms.exists(srcVid) {
					t.Fatalf("copy mode must invoke CopyFile and keep source")
				}
			case config.OrganizeModeHardlink:
				if len(ms.linkCalls) != 1 || !strings.HasPrefix(ms.linkCalls[0], string(storage.LinkHard)+":") || !ms.exists(srcVid) {
					t.Fatalf("hardlink mode calls=%v sourceExists=%v", ms.linkCalls, ms.exists(srcVid))
				}
			case config.OrganizeModeSymlink:
				if len(ms.linkCalls) != 1 || !strings.HasPrefix(ms.linkCalls[0], string(storage.LinkSoft)+":") || !ms.exists(srcVid) {
					t.Fatalf("symlink mode calls=%v sourceExists=%v", ms.linkCalls, ms.exists(srcVid))
				}
			case config.OrganizeModeInplace:
				if !ms.exists("/dl/jav/SSIS-001/SSIS-001.mp4") {
					t.Fatalf("inplace mode must rename in-place inside source dir")
				}
			case config.OrganizeModeMove, config.OrganizeModeReorganize:
				if ms.exists(srcDir) || !ms.exists("/media/jav/三上悠亚/SSIS-001 日本語タイトル/SSIS-001.mp4") {
					t.Fatalf("%s mode did not move to target dir", mode)
				}
			}
		})
	}

	// 2. Real storage.NewLocalClient test for move/copy/hardlink.
	t.Run("local_client_hardlink_and_copy", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "inbox", "jav", "SSIS-001"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "library", "jav"), 0o755); err != nil {
			t.Fatal(err)
		}
		srcFile := filepath.Join(root, "inbox", "jav", "SSIS-001", "movie.mp4")
		f, err := os.Create(srcFile)
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Truncate(2 << 20)
		_ = f.Close()
		_ = os.Chtimes(srcFile, now.Add(-time.Hour), now.Add(-time.Hour))
		_ = os.Chtimes(filepath.Dir(srcFile), now.Add(-time.Hour), now.Add(-time.Hour))

		lc, err := storage.NewLocalClient(root)
		if err != nil {
			t.Fatal(err)
		}
		database := newTestDB(t)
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
				cfg.Categories[i].OrganizeMode = config.OrganizeModeHardlink
			}
		}
		if err := database.SaveConfig(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
			WithScraperFactory(scraperFactory),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(context.Background(), nil, "manual")
		if err != nil || rec.JavCount != 1 {
			t.Fatalf("LocalClient hardlink RunOnce = (%+v, %v)", rec, err)
		}
		dstFile := filepath.Join(root, "library", "jav", "三上悠亚", "SSIS-001 日本語タイトル", "SSIS-001.mp4")
		if _, err := os.Stat(dstFile); err != nil {
			t.Fatalf("expected hardlinked file at %s: %v", dstFile, err)
		}
		if _, err := os.Stat(srcFile); err != nil {
			t.Fatalf("expected source kept intact on hardlink: %v", err)
		}
	})

	// 3. Mock 115 backend without FileLinkClient returns clear error on hardlink.
	t.Run("115_unsupported_hardlink_error", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.Backend115) // does NOT implement FileLinkClient
		inbox := ms.ensurePath("/dl/jav")
		ms.ensurePath("/media/jav")
		d := ms.addDir(inbox, "SSIS-001", settledMtime)
		ms.addFile(d, "movie.mp4", 200<<20, settledMtime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_a_2;CID=c;SEID=s"
		cfg.JavInbox = "/dl/jav"
		cfg.JavLibrary = "/media/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator.Enabled = false
		cfg.Engine.DryRun = false
		cfg.Engine.SettleMinutes = 5
		for i := range cfg.Categories {
			if cfg.Categories[i].ID == "jav" {
				cfg.Categories[i].OrganizeMode = config.OrganizeModeHardlink
			}
		}
		if err := database.SaveConfig(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}
		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(context.Background(), nil, "manual")
		if err == nil || (!strings.Contains(err.Error(), "hardlink") && !strings.Contains(err.Error(), "不支持")) {
			t.Fatalf("expected clear hardlink unsupported error, got rec=%+v err=%v", rec, err)
		}
		if !ms.exists(d) {
			t.Fatalf("source dir must remain untouched on hardlink error")
		}
	})
}

func TestV2OrganizePlanPreviewBeforeLiveAndPartialAssetsRetry(t *testing.T) {
	now := time.Unix(1700000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	t.Run("preview_before_live_and_approve_plan", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockStorage(config.BackendCD2)
		inbox := ms.ensurePath("/dl/jav")
		ms.ensurePath("/media/jav")
		d := ms.addDir(inbox, "SSIS-001", settledMtime)
		vid := ms.addFile(d, "movie.mp4", 200<<20, settledMtime)

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.JavInbox = "/dl/jav"
		cfg.JavLibrary = "/media/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Engine.DryRun = false
		cfg.Engine.PreviewBeforeLive = true
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(context.Background(), nil, "manual")
		if err != nil || rec.ReviewCount != 1 {
			t.Fatalf("RunOnce preview_before_live = (%+v, %v)", rec, err)
		}
		if !ms.exists(vid) {
			t.Fatalf("PreviewBeforeLive must hold source file without moving")
		}
		plans, err := eng.ListOrganizePlans(context.Background(), rec.ID, "", 10)
		if err != nil || len(plans) != 1 || plans[0].Status != "planned" {
			t.Fatalf("ListOrganizePlans = (%+v, %v)", plans, err)
		}

		hist, err := eng.ApproveOrganizePlan(context.Background(), plans[0].ID)
		if err != nil || hist == nil || hist.Action != "ingested" {
			t.Fatalf("ApproveOrganizePlan = (%+v, %v)", hist, err)
		}
		if !ms.exists("/media/jav/三上悠亚/SSIS-001 日本語タイトル/SSIS-001.mp4") {
			t.Fatalf("expected target file after ApproveOrganizePlan")
		}
		after, _ := eng.ListOrganizePlans(context.Background(), rec.ID, "", 10)
		if len(after) != 1 || after[0].Status != "applied" {
			t.Fatalf("expected plan status applied, got %+v", after)
		}
	})

	t.Run("partial_assets_and_retry_only_failed_steps", func(t *testing.T) {
		database := newTestDB(t)
		ms := newMockLinkCopyStorage(config.BackendCD2)
		inbox := ms.ensurePath("/dl/jav")
		ms.ensurePath("/media/jav")
		d := ms.addDir(inbox, "SSIS-001", settledMtime)
		ms.addFile(d, "movie.mp4", 200<<20, settledMtime)

		// Inject NFO upload failure on first run.
		ms.failOnUpload["movie.nfo"] = errors.New("mock nfo write error")

		cfg := config.DefaultConfig()
		cfg.Backend = config.BackendCD2
		cfg.Cd2Address = "127.0.0.1:19798"
		cfg.Cd2Token = "tok"
		cfg.JavInbox = "/dl/jav"
		cfg.JavLibrary = "/media/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.Mode = config.ArtworkModeCloud
		cfg.Artwork.GenerateNFO = true
		cfg.Engine.DryRun = false
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)
		rec, err := eng.RunOnce(context.Background(), nil, "manual")
		if err != nil {
			t.Fatalf("RunOnce error = %v", err)
		}
		if rec.JavCount != 1 {
			t.Fatalf("video move should succeed even when NFO fails: %+v", rec)
		}
		partialJobs, err := eng.ListScrapeJobs(context.Background(), "partial_assets", 10)
		if err != nil || len(partialJobs) != 1 || partialJobs[0].FailedStep != "nfo" {
			t.Fatalf("expected partial_assets nfo job, got %+v (err=%v)", partialJobs, err)
		}

		// Clear failure and retry only failed asset steps.
		delete(ms.failOnUpload, "movie.nfo")
		retried, err := eng.RetryScrapeJob(context.Background(), partialJobs[0].ID)
		if err != nil || retried.Status != "done" || retried.Attempts < 2 {
			t.Fatalf("RetryScrapeJob = (%+v, %v)", retried, err)
		}
		if !ms.exists("/media/jav/三上悠亚/SSIS-001 日本語タイトル/movie.nfo") {
			t.Fatalf("expected movie.nfo created after RetryScrapeJob")
		}
	})
}

func TestV2ReviewURLScrapeFieldLockAndLegacyCompat(t *testing.T) {
	database := newTestDB(t)
	urlFactory := func(c config.AppConfig) (*scraper.Engine, error) {
		sc, err := scraper.New(scraper.Config{
			ProviderPriority: []string{"FANZA", "JAVDB"},
			MaxSources:       1,
			FastWinGrace:     50 * time.Millisecond,
			Providers:        disabledBuiltinProviderMap("FANZA", "JAVDB"),
		})
		if err != nil {
			return nil, err
		}
		sc.Register(&mockURLScraperProvider{
			mockScraperProvider: mockScraperProvider{
				name: "FANZA",
				search: func(context.Context, providers.Query) ([]metadata.SearchCandidate, error) {
					return []metadata.SearchCandidate{{ID: "url-1", Number: "SSIS-001", Provider: "FANZA", Title: "URL Scraped Title", Score: 9.8}}, nil
				},
				movie: func(context.Context, string) (*metadata.Movie, error) {
					return &metadata.Movie{ID: "url-1", Number: "SSIS-001", Provider: "FANZA", Title: "URL Scraped Title", Actors: []string{"三上悠亜"}}, nil
				},
			},
			matchURL: func(raw string) (string, bool) {
				if strings.Contains(raw, "fanza.example/ssis001") {
					return "url-1", true
				}
				return "", false
			},
		})
		sc.Register(&mockScraperProvider{
			name: "JAVDB",
			search: func(context.Context, providers.Query) ([]metadata.SearchCandidate, error) {
				return []metadata.SearchCandidate{{ID: "db-1", Number: "SSIS-001", Provider: "JAVDB", Title: "JAVDB Candidate Title", Score: 8.5}}, nil
			},
			movie: func(context.Context, string) (*metadata.Movie, error) {
				return &metadata.Movie{
					ID:              "db-1",
					Number:          "SSIS-001",
					Provider:        "JAVDB",
					Title:           "JAVDB Candidate Title",
					OriginalTitle:   "日本語オリジナルタイトル",
					TranslatedTitle: "旧机翻标题",
					Actors:          []string{"三上悠亚"},
				}, nil
			},
		})
		return sc, nil
	}

	cfg := config.DefaultConfig()
	cfg.JavLibrary = "/media/jav"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	eng := New(database, NewHub(), WithScraperFactory(urlFactory))

	item := &db.ReviewItem{
		SourceKey:      "cd2:mixed:rev1",
		SourceDir:      "/dl",
		SourceID:       "rev1",
		SourceName:     "UNKNOWN.mp4",
		IsDir:          false,
		RouteHint:      "mixed",
		DetectedType:   "jav",
		DetectedNumber: "",
		FilesJSON:      `[{"id":"rev1","name":"UNKNOWN.mp4","size":209715200,"is_dir":false}]`,
		Status:         "pending",
	}
	if err := database.UpsertReviewItem(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	loaded, err := database.GetReviewItemBySourceKey(context.Background(), item.SourceKey)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Direct URL scrape populates movie metadata without needing a prior parsed number.
	afterURL, err := eng.RescrapeReviewItemDetailed(context.Background(), loaded.ID, ReviewRescrapeOptions{
		MediaType: "jav",
		URL:       "https://fanza.example/ssis001",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(URL) error = %v", err)
	}
	if afterURL.PreviewTargetDir != "/media/jav/三上悠亜/SSIS-001 URL Scraped Title" {
		t.Fatalf("unexpected URL scrape preview: %q", afterURL.PreviewTargetDir)
	}

	// 2. Switch candidate to JAVDB while locking "title" -> actors/provider update, locked title stays "URL Scraped Title"!
	afterLock, err := eng.RescrapeReviewItemDetailed(context.Background(), loaded.ID, ReviewRescrapeOptions{
		Number:       "SSIS-001",
		MediaType:    "jav",
		Provider:     "JAVDB",
		MovieID:      "db-1",
		LockedFields: []string{"title"},
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(LockedFields) error = %v", err)
	}
	mv, _ := unmarshalScrapedPayload(afterLock.ScrapedJSON)
	if mv == nil || mv.Title != "URL Scraped Title" || !slices.Contains(mv.Actors, "三上悠亚") || !slices.Equal(mv.LockedFields, []string{"title"}) {
		t.Fatalf("expected locked title preserved & actors updated, got %+v", mv)
	}

	// 2b. Omitting LockedFields (nil) inherits existing locks -> title stays locked.
	afterNilLocks, err := eng.RescrapeReviewItemDetailed(context.Background(), loaded.ID, ReviewRescrapeOptions{
		Number:       "SSIS-001",
		MediaType:    "jav",
		Provider:     "JAVDB",
		MovieID:      "db-1",
		LockedFields: nil,
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(nil LockedFields) error = %v", err)
	}
	mvNil, _ := unmarshalScrapedPayload(afterNilLocks.ScrapedJSON)
	if mvNil == nil || mvNil.Title != "URL Scraped Title" || !slices.Equal(mvNil.LockedFields, []string{"title"}) {
		t.Fatalf("omitted LockedFields should inherit existing lock, got %+v", mvNil)
	}

	// 2c. Explicit empty slice LockedFields: []string{} unlocks ALL fields -> JAVDB title overwrites and LockedFields is cleared.
	afterUnlockAll, err := eng.RescrapeReviewItemDetailed(context.Background(), loaded.ID, ReviewRescrapeOptions{
		Number:       "SSIS-001",
		MediaType:    "jav",
		Provider:     "JAVDB",
		MovieID:      "db-1",
		LockedFields: []string{},
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(unlock all) error = %v", err)
	}
	mvUnlocked, _ := unmarshalScrapedPayload(afterUnlockAll.ScrapedJSON)
	if mvUnlocked == nil || mvUnlocked.Title != "旧机翻标题" || mvUnlocked.TranslatedTitle != "旧机翻标题" || len(mvUnlocked.LockedFields) != 0 {
		t.Fatalf("explicit empty LockedFields must unlock all fields and clear LockedFields, got %+v", mvUnlocked)
	}
	if afterUnlockAll.PreviewTargetDir != "/media/jav/三上悠亚/SSIS-001 旧机翻标题" {
		t.Fatalf("unexpected unlocked preview target dir: %q", afterUnlockAll.PreviewTargetDir)
	}

	// 2d. JAV manual title is preserved in ManualTitle, Movie.Title, and PreviewTargetDir without breaking empty-title scraping.
	afterManualTitle, err := eng.RescrapeReviewItemDetailed(context.Background(), loaded.ID, ReviewRescrapeOptions{
		Number:      "SSIS-001",
		MediaType:   "jav",
		Provider:    "JAVDB",
		MovieID:     "db-1",
		ManualTitle: "人工修订日区标题",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(JAV ManualTitle) error = %v", err)
	}
	if afterManualTitle.ManualTitle != "人工修订日区标题" {
		t.Fatalf("JAV ManualTitle = %q, want 人工修订日区标题", afterManualTitle.ManualTitle)
	}
	if afterManualTitle.PreviewTargetDir != "/media/jav/三上悠亚/SSIS-001 人工修订日区标题" {
		t.Fatalf("JAV ManualTitle PreviewTargetDir = %q", afterManualTitle.PreviewTargetDir)
	}
	mvManual, _ := unmarshalScrapedPayload(afterManualTitle.ScrapedJSON)
	if mvManual == nil || mvManual.Title != "人工修订日区标题" || mvManual.TranslatedTitle != "" || mvManual.OriginalTitle != "日本語オリジナルタイトル" {
		t.Fatalf("JAV ManualTitle must set Title, clear stale TranslatedTitle, and preserve OriginalTitle: %+v", mvManual)
	}

	// 2e. Clearing ManualTitle (empty) restores normal scraped title and TranslatedTitle.
	afterClearManual, err := eng.RescrapeReviewItemDetailed(context.Background(), loaded.ID, ReviewRescrapeOptions{
		Number:      "SSIS-001",
		MediaType:   "jav",
		Provider:    "JAVDB",
		MovieID:     "db-1",
		ManualTitle: "",
	})
	if err != nil {
		t.Fatalf("RescrapeReviewItemDetailed(clear JAV ManualTitle) error = %v", err)
	}
	if afterClearManual.ManualTitle != "" || afterClearManual.PreviewTargetDir != "/media/jav/三上悠亚/SSIS-001 旧机翻标题" {
		t.Fatalf("clearing JAV ManualTitle should restore scraped title, got manual=%q dir=%q", afterClearManual.ManualTitle, afterClearManual.PreviewTargetDir)
	}
	mvCleared, _ := unmarshalScrapedPayload(afterClearManual.ScrapedJSON)
	if mvCleared == nil || mvCleared.Title != "旧机翻标题" || mvCleared.TranslatedTitle != "旧机翻标题" {
		t.Fatalf("clearing JAV ManualTitle should keep scraped TranslatedTitle: %+v", mvCleared)
	}

	// 2f. TPDB branch also honors explicit empty LockedFields: []string{} (unlock all) vs nil (inherit).
	tpdbSrv := newMockTPDBServer(t)
	defer tpdbSrv.Close()
	western := presetByID(t, "western")
	western.Enabled = true
	western.LibraryDir = "/media/western"
	cfg.Categories = append(cfg.EffectiveCategories(), western)
	cfg.TPDB.Enabled = true
	cfg.TPDB.BaseURL = tpdbSrv.URL
	cfg.TPDB.APIKey = "tpdb-key"
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	tpdbItem := &db.ReviewItem{
		SourceKey:    "cd2:mixed:tpdb1",
		SourceDir:    "/dl",
		SourceID:     "tpdb1",
		SourceName:   "Brazzers.24.05.01.Scene.mp4",
		IsDir:        false,
		RouteHint:    "mixed",
		DetectedType: "western",
		FilesJSON:    `[{"id":"tpdb1","name":"Brazzers.24.05.01.Scene.mp4","size":209715200,"is_dir":false}]`,
		Status:       "pending",
	}
	if err := database.UpsertReviewItem(context.Background(), tpdbItem); err != nil {
		t.Fatal(err)
	}
	tpdbLoaded, err := database.GetReviewItemBySourceKey(context.Background(), tpdbItem.SourceKey)
	if err != nil {
		t.Fatal(err)
	}
	// First select scene-1, then switch to scene-2 while locking title -> keeps "Sunny Pool Party".
	if _, err := eng.RescrapeReviewItemDetailed(context.Background(), tpdbLoaded.ID, ReviewRescrapeOptions{
		MediaType: "western",
		Provider:  "TPDB",
		MovieID:   "scene-1",
	}); err != nil {
		t.Fatalf("TPDB initial GetScene error = %v", err)
	}
	tpdbLocked, err := eng.RescrapeReviewItemDetailed(context.Background(), tpdbLoaded.ID, ReviewRescrapeOptions{
		MediaType:    "western",
		Provider:     "TPDB",
		MovieID:      "scene-2",
		LockedFields: []string{"title"},
	})
	if err != nil {
		t.Fatalf("TPDB lock title error = %v", err)
	}
	mvTPDBLocked, _ := unmarshalScrapedPayload(tpdbLocked.ScrapedJSON)
	if mvTPDBLocked == nil || mvTPDBLocked.Title != "Sunny Pool Party" || !slices.Equal(mvTPDBLocked.LockedFields, []string{"title"}) {
		t.Fatalf("TPDB locked title mismatch: %+v", mvTPDBLocked)
	}
	// Explicit empty slice unlocks all in TPDB -> title updates to "Midnight Rooftop" and LockedFields clears.
	tpdbUnlocked, err := eng.RescrapeReviewItemDetailed(context.Background(), tpdbLoaded.ID, ReviewRescrapeOptions{
		MediaType:    "western",
		Provider:     "TPDB",
		MovieID:      "scene-2",
		LockedFields: []string{},
	})
	if err != nil {
		t.Fatalf("TPDB unlock all error = %v", err)
	}
	mvTPDBUnlocked, _ := unmarshalScrapedPayload(tpdbUnlocked.ScrapedJSON)
	if mvTPDBUnlocked == nil || mvTPDBUnlocked.Title != "Midnight Rooftop" || len(mvTPDBUnlocked.LockedFields) != 0 {
		t.Fatalf("TPDB unlock all failed: %+v", mvTPDBUnlocked)
	}

	// TPDB manual title applies to Movie.Title / PreviewTargetDir, clears stale TranslatedTitle, and preserves OriginalTitle.
	mvTPDBUnlocked.TranslatedTitle = "旧欧美机翻标题"
	if err := database.UpdateReviewItemScrape(context.Background(), tpdbLoaded.ID, db.ReviewScrapeUpdate{
		ManualType:       "western",
		ScrapedJSON:      marshalScrapedPayload(mvTPDBUnlocked, nil),
		PreviewTargetDir: tpdbUnlocked.PreviewTargetDir,
		PreviewFilesJSON: tpdbUnlocked.PreviewFilesJSON,
		DeletedFilesJSON: tpdbUnlocked.DeletedFilesJSON,
	}); err != nil {
		t.Fatalf("seed TPDB TranslatedTitle: %v", err)
	}
	tpdbManual, err := eng.RescrapeReviewItemDetailed(context.Background(), tpdbLoaded.ID, ReviewRescrapeOptions{
		MediaType:    "western",
		Provider:     "TPDB",
		MovieID:      "scene-2",
		ManualTitle:  "人工欧美标题",
		LockedFields: []string{"title"},
	})
	if err != nil {
		t.Fatalf("TPDB ManualTitle error = %v", err)
	}
	if tpdbManual.ManualTitle != "人工欧美标题" || tpdbManual.PreviewTargetDir != "/media/western/Vixen/2024-06-15 人工欧美标题" {
		t.Fatalf("TPDB ManualTitle preview mismatch: manual=%q dir=%q", tpdbManual.ManualTitle, tpdbManual.PreviewTargetDir)
	}
	mvTPDBManual, _ := unmarshalScrapedPayload(tpdbManual.ScrapedJSON)
	if mvTPDBManual == nil || mvTPDBManual.Title != "人工欧美标题" || mvTPDBManual.TranslatedTitle != "" || mvTPDBManual.OriginalTitle != "Midnight Rooftop" {
		t.Fatalf("TPDB ManualTitle must override Title, clear TranslatedTitle, and keep OriginalTitle: %+v", mvTPDBManual)
	}

	// 3. Verify unmarshalScrapedPayload legacy compat (bare Movie JSON vs wrapped JSON).
	bareMovie, _ := unmarshalScrapedPayload(`{"id":"m1","number":"ABP-123","title":"Legacy Bare"}`)
	if bareMovie == nil || bareMovie.Number != "ABP-123" || bareMovie.Title != "Legacy Bare" {
		t.Fatalf("bare scraped_json compat failed: %+v", bareMovie)
	}
	wrappedMovie, wrappedCands := unmarshalScrapedPayload(`{"movie":{"id":"m2","number":"SSIS-002","title":"Wrapped"},"candidates":[{"id":"c1","number":"SSIS-002","provider":"FANZA"}]}`)
	if wrappedMovie == nil || wrappedMovie.Title != "Wrapped" || len(wrappedCands) != 1 {
		t.Fatalf("wrapped scraped_json compat failed: movie=%+v cands=%+v", wrappedMovie, wrappedCands)
	}
}

func TestV2EngineReplacementWorkflow(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	libRel := "/library/jav/三上悠亚/SSIS-001 Title"
	inRel := "/inbox/SSIS-001-4K-C"
	if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(libRel)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(inRel)), 0o755); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(root, filepath.FromSlash(libRel), "SSIS-001.mp4")
	newPath := filepath.Join(root, filepath.FromSlash(inRel), "SSIS-001-C.mp4")
	if err := os.WriteFile(oldPath, []byte("OLD-1080P"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("NEW-4K-SUBBED-CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}

	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	database := newTestDB(t)
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = root
	cfg.JavInbox = "/inbox"
	cfg.JavLibrary = "/library/jav"
	cfg.Replacement = config.DefaultReplacementConfig()
	cfg.Replacement.Enabled = true
	cfg.Replacement.AutoReplace = true
	cfg.Replacement.RecycleDir = "/library/.kurakeep_recycle"
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
		WithOpDelayOverride(0, 0),
	)

	mi := &db.MediaItem{StorageScope: lc.StorageInstanceID(), CategoryID: "jav", Number: "SSIS-001", TargetDir: libRel}
	if err := database.UpsertMediaItem(ctx, mi); err != nil {
		t.Fatal(err)
	}
	plan, err := eng.PreviewReplacement(ctx, replacement.PreviewRequest{
		MediaItemID: mi.ID,
		Existing: replacement.Version{
			Number: "SSIS-001",
			Dir:    libRel,
			Files:  []replacement.VideoFile{{Path: libRel + "/SSIS-001.mp4", FileID: libRel + "/SSIS-001.mp4", Size: 9, Quality: "1080P", HasSubtitle: false}},
		},
		Incoming: replacement.Version{
			Number: "SSIS-001",
			Dir:    inRel,
			Files:  []replacement.VideoFile{{Path: inRel + "/SSIS-001-C.mp4", FileID: inRel + "/SSIS-001-C.mp4", Size: int64(len("NEW-4K-SUBBED-CONTENT")), Quality: "4K", HasSubtitle: true}},
		},
	})
	if err != nil || plan.Decision != replacement.DecisionReplace {
		t.Fatalf("PreviewReplacement = (%+v, %v)", plan, err)
	}

	res, err := eng.ExecuteReplacement(ctx, plan, mi.ID)
	if err != nil || res.RecordID <= 0 {
		t.Fatalf("ExecuteReplacement = (%+v, %v)", res, err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(libRel), "SSIS-001-C.mp4")); err != nil {
		t.Fatalf("expected upgraded file installed in library: %v", err)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("expected old file moved to recycle_dir")
	}

	recs, err := eng.ListReplacements(ctx, "replaced", mi.ID, 10)
	if err != nil || len(recs) != 1 {
		t.Fatalf("ListReplacements = (%+v, %v)", recs, err)
	}

	restored, err := eng.RestoreReplacement(ctx, res.RecordID)
	if err != nil || restored.Status != "restored" {
		t.Fatalf("RestoreReplacement = (%+v, %v)", restored, err)
	}
	if _, err := os.Stat(oldPath); err != nil {
		t.Fatalf("expected old file restored cleanly to %s: %v", oldPath, err)
	}
}
