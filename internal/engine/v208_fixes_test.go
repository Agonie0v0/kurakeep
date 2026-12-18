package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

func TestV208_ReplacementRenamesByTemplatePreservesAssetsAndRefreshesEmby(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	oldTime := now.Add(-2 * time.Hour)
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	var (
		mu             sync.Mutex
		refreshTargets []string
	)
	embySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/Library/Media/Updated") {
			body, _ := io.ReadAll(r.Body)
			var payload struct {
				Updates []struct {
					Path string `json:"Path"`
				} `json:"Updates"`
			}
			_ = json.Unmarshal(body, &payload)
			mu.Lock()
			for _, u := range payload.Updates {
				refreshTargets = append(refreshTargets, u.Path)
			}
			mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer embySrv.Close()

	root := t.TempDir()
	lc, err := storage.NewLocalClient(root)
	if err != nil {
		t.Fatal(err)
	}
	database := newTestDB(t)

	mi, oldPaths := seedLocalLibraryMovie(
		t, database, root, lc,
		"/library/jav/三上悠亚/SSIS-001 日本語タイトル",
		[]string{"SSIS-001-720p.mp4"},
		"SSIS-001", "720P",
		[][]byte{bytes.Repeat([]byte("7"), 500000)},
		oldTime,
		[]string{"poster.jpg", "movie.nfo"},
	)

	inDir := filepath.Join(root, "inbox", "jav", "SSIS-001-4K")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	inVid := filepath.Join(inDir, "[ad-site]SSIS-001-4K.mp4")
	inSub := filepath.Join(inDir, "[ad-site]SSIS-001-4K.srt")
	if err := os.WriteFile(inVid, bytes.Repeat([]byte("4"), 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inSub, []byte("1\n00:00:01,000 --> 00:00:02,000\nhi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(inVid, oldTime, oldTime)
	_ = os.Chtimes(inSub, oldTime, oldTime)
	_ = os.Chtimes(inDir, oldTime, oldTime)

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
	cfg.Replacement.Enabled = true
	cfg.Replacement.AutoReplace = true
	cfg.Emby.Enabled = true
	cfg.Emby.BaseURL = embySrv.URL
	cfg.Emby.APIKey = "emby-test-key"
	cfg.Emby.PathMappings = []config.PathMapping{{CloudPrefix: "/library/jav", EmbyPrefix: "/media/jav"}}
	cfg.Emby.RefreshDelaySec = 0
	cfg.Emby.VerifyDelayMin = 0
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return lc, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	rec, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil || rec.IngestedCount != 1 {
		t.Fatalf("RunOnce = (%+v, %v)", rec, err)
	}

	// Wait briefly for post-replacement Emby goroutine.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(refreshTargets)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	eng.Stop()

	// Video and incoming subtitle must both be renamed per template (no "[ad-site]" prefix!).
	if _, err := os.Stat(v202OSPath(root, "/library/jav/三上悠亚/SSIS-001 日本語タイトル/SSIS-001.mp4")); err != nil {
		t.Fatalf("expected renamed video SSIS-001.mp4: %v", err)
	}
	if _, err := os.Stat(v202OSPath(root, "/library/jav/三上悠亚/SSIS-001 日本語タイトル/SSIS-001.srt")); err != nil {
		t.Fatalf("expected renamed subtitle SSIS-001.srt: %v", err)
	}
	if _, err := os.Stat(v202OSPath(root, oldPaths[0])); !os.IsNotExist(err) {
		t.Fatalf("expected old 720p moved to recycle")
	}
	for _, sc := range []string{"poster.jpg", "movie.nfo"} {
		if _, err := os.Stat(v202OSPath(root, "/library/jav/三上悠亚/SSIS-001 日本語タイトル/"+sc)); err != nil {
			t.Fatalf("compatible asset %s must be preserved: %v", sc, err)
		}
	}

	files, _ := database.ListMediaFiles(ctx, mi.ID)
	var names []string
	for _, f := range files {
		names = append(names, f.FileName)
	}
	if !slices.Contains(names, "SSIS-001.mp4") {
		t.Fatalf("expected SSIS-001.mp4 in media_files, got %v", names)
	}

	mu.Lock()
	gotRefresh := slices.Clone(refreshTargets)
	mu.Unlock()
	if !slices.Contains(gotRefresh, "/media/jav/三上悠亚/SSIS-001 日本語タイトル") {
		t.Fatalf("expected Emby refresh path for replaced item, got %v", gotRefresh)
	}
}

func TestV208_115NumericCIDAndNestedSubdirAutoReplace(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1736000000, 0)
	oldTime := now.Add(-2 * time.Hour)
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	database := newTestDB(t)
	ms := newMockStorage(config.Backend115)
	ms.strictMissingDirs = true

	// Seed numeric CID library root ("2847192341") and numeric CID movie dir ("2847199999").
	const libCID = "2847192341"
	const movieCID = "2847199999"
	const actorCID = "2847198888"
	ms.mu.Lock()
	ms.nodes[libCID] = &mockNode{id: libCID, parentID: "0", name: "javlib", isDir: true, mtime: oldTime.Unix()}
	ms.nodes[actorCID] = &mockNode{id: actorCID, parentID: libCID, name: "三上悠亚", isDir: true, mtime: oldTime.Unix()}
	ms.nodes[movieCID] = &mockNode{id: movieCID, parentID: actorCID, name: "SSIS-001", isDir: true, mtime: oldTime.Unix()}
	ms.mu.Unlock()
	oldFileID := ms.addFile(movieCID, "SSIS-001-720p.mp4", 300<<20, oldTime.Unix())

	inboxCID := ms.ensurePath("/inbox/jav")
	workDirID := ms.addDir(inboxCID, "SSIS-001-4K", oldTime.Unix())
	subDirID := ms.addDir(workDirID, "HDMV", oldTime.Unix())
	ms.addFile(subDirID, "SSIS-001.4k.mp4", 900<<20, oldTime.Unix())

	cfg := config.DefaultConfig()
	cfg.Backend = config.Backend115
	cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = libCID
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Artwork.Enabled = false
	cfg.Artwork.GenerateNFO = false
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 5
	cfg.Replacement.Enabled = true
	cfg.Replacement.AutoReplace = true
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	scope := storageInstanceID(cfg, ms)
	libRootRow := &db.LibraryRoot{
		Name:         "115 JAV",
		CategoryID:   "jav",
		Backend:      config.Backend115,
		RootKind:     "library",
		RootPath:     libCID,
		StorageScope: scope,
		Status:       "online",
	}
	if err := database.UpsertLibraryRoot(ctx, libRootRow); err != nil {
		t.Fatal(err)
	}
	mi := &db.MediaItem{
		RootID:        libRootRow.ID,
		ItemKey:       db.CanonicalMediaItemKeyForScope(scope, "/javlib/三上悠亚/SSIS-001", "jav:ssis-001"),
		CategoryID:    "jav",
		Number:        "SSIS-001",
		Title:         "SSIS-001",
		QualityTier:   "720P",
		TargetDir:     "/javlib/三上悠亚/SSIS-001",
		TargetDirID:   movieCID,
		PrimaryFileID: oldFileID,
		FileSize:      300 << 20,
		StorageScope:  scope,
	}
	if err := database.UpsertMediaItem(ctx, mi); err != nil {
		t.Fatal(err)
	}
	if err := database.ReplaceMediaFilesForItem(ctx, mi.ID, []db.MediaFile{{
		Kind:          "video",
		FileName:      "SSIS-001-720p.mp4",
		FilePath:      "/javlib/三上悠亚/SSIS-001/SSIS-001-720p.mp4",
		StorageFileID: oldFileID,
		Size:          300 << 20,
		Mtime:         oldTime.Unix(),
	}}); err != nil {
		t.Fatal(err)
	}

	eng := New(database, NewHub(),
		WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
		WithScraperFactory(scraperFactory),
		WithNowFunc(func() time.Time { return now }),
		WithOpDelayOverride(0, 0),
	)
	rec, err := eng.RunOnce(ctx, nil, "manual")
	if err != nil || rec.IngestedCount != 1 {
		t.Fatalf("115 CID RunOnce = (%+v, %v)", rec, err)
	}

	// Verify recycle dir was created directly under libCID (NOT failed with "/2847192341/.kurakeep_recycle"),
	// and new file is moved + renamed into movieCID.
	children, err := ms.ListDir(ctx, movieCID)
	if err != nil {
		t.Fatal(err)
	}
	var movieFileNames []string
	for _, c := range children {
		movieFileNames = append(movieFileNames, c.Name)
	}
	if !slices.Contains(movieFileNames, "SSIS-001.mp4") || slices.Contains(movieFileNames, "SSIS-001-720p.mp4") {
		t.Fatalf("unexpected files in 115 movieCID %s: %v", movieCID, movieFileNames)
	}

	libEntries, err := ms.ListDir(ctx, libCID)
	if err != nil {
		t.Fatal(err)
	}
	recycleRootID := ""
	for _, e := range libEntries {
		if e.IsDir && e.Name == ".kurakeep_recycle" {
			recycleRootID = e.ID
			break
		}
	}
	if recycleRootID == "" {
		t.Fatalf("expected .kurakeep_recycle inside libCID %s, got entries=%+v", libCID, libEntries)
	}
	recycleRuns, err := ms.ListDir(ctx, recycleRootID)
	if err != nil || len(recycleRuns) != 1 || !recycleRuns[0].IsDir {
		t.Fatalf("expected 1 run folder inside .kurakeep_recycle (%s), got %+v (err=%v)", recycleRootID, recycleRuns, err)
	}
	recycledFiles, err := ms.ListDir(ctx, recycleRuns[0].ID)
	if err != nil || len(recycledFiles) != 1 || recycledFiles[0].Name != "SSIS-001-720p.mp4" {
		t.Fatalf("expected SSIS-001-720p.mp4 inside recycle run dir, got %+v (err=%v)", recycledFiles, err)
	}
}

func TestV208_IngestSyncsFullCatalogAndIdentity(t *testing.T) {
	now := time.Unix(1736000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()

	hdPoster := makeEngineTestJPEG(t, 1200, 900)
	fanart := makeEngineTestJPEG(t, 1600, 900)
	artSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		switch r.URL.Path {
		case "/poster.jpg":
			_, _ = w.Write(hdPoster)
		case "/fanart.jpg":
			_, _ = w.Write(fanart)
		default:
			http.NotFound(w, r)
		}
	}))
	defer artSrv.Close()

	scraperFactory := func(config.AppConfig) (*scraper.Engine, error) {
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
				return []metadata.SearchCandidate{{ID: "ssis001", Number: "SSIS-001", Provider: "FANZA", Title: "Synced Movie", Score: 9.5}}, nil
			},
			movie: func(context.Context, string) (*metadata.Movie, error) {
				return &metadata.Movie{
					ID:          "ssis001",
					Number:      "SSIS-001",
					Title:       "Synced Movie",
					Provider:    "FANZA",
					Summary:     "Full synced plot summary",
					Director:    "Director Yamada",
					Maker:       "S1 NO.1 STYLE",
					Label:       "S1",
					Series:      "Best Series",
					ReleaseDate: "2024-06-01",
					Runtime:     120,
					Actors:      []string{"三上悠亜"},
					Genres:      []string{"Drama"},
					Tags:        []string{"4K"},
					HDPosterURL: artSrv.URL + "/poster.jpg",
					BigCoverURL: artSrv.URL + "/fanart.jpg",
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
	ms.ensurePath("/library/jav")
	srcDir := ms.addDir(javInbox, "SSIS-001", settledMtime)
	ms.addFile(srcDir, "SSIS-001.mp4", 300<<20, settledMtime)

	cfg := config.DefaultConfig()
	cfg.Backend = config.Backend115
	cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
	cfg.JavInbox = "/inbox/jav"
	cfg.JavLibrary = "/library/jav"
	cfg.Scraper.Enabled = true
	cfg.Translator.Enabled = false
	cfg.Artwork = config.ArtworkConfig{
		Enabled:         true,
		Mode:            config.ArtworkModeCloud,
		OverwritePolicy: config.OverwriteReplace,
		DownloadPoster:  true,
		DownloadThumb:   true,
		DownloadFanart:  true,
		PreferHDPoster:  true,
		GenerateNFO:     true,
	}
	cfg.Subtitle = config.SubtitleConfig{
		Enabled:         true,
		OnlineEnabled:   true,
		OnlineProviders: []string{"opensubtitles"},
		PreferredLangs:  []string{"zh-Hans"},
		AutoBackfill:    true,
	}
	cfg.Engine.DryRun = false
	cfg.Engine.MinVideoMB = 1
	cfg.Engine.SettleMinutes = 5
	if err := database.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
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
	if err != nil || rec.JavCount != 1 {
		t.Fatalf("RunOnce = (%+v, %v)", rec, err)
	}

	items, total, err := database.QueryMediaItems(context.Background(), db.MediaFilter{PageSize: 10})
	if err != nil || total != 1 || len(items) != 1 {
		t.Fatalf("QueryMediaItems = (%+v, %d, %v)", items, total, err)
	}
	mi := items[0]
	if mi.Summary != "Full synced plot summary" || mi.Maker != "S1 NO.1 STYLE" || mi.Director != "Director Yamada" || mi.Year != 2024 || mi.Runtime != 120 || !mi.HasSubtitle || !strings.Contains(mi.NFOXML, "<title>Synced Movie</title>") {
		t.Fatalf("media_item not fully synced: %+v", mi)
	}

	assets, err := database.ListMediaAssets(context.Background(), mi.ID)
	if err != nil {
		t.Fatal(err)
	}
	byKind := map[string]db.MediaAsset{}
	for _, a := range assets {
		byKind[a.Kind] = a
	}
	for _, wantKind := range []string{"poster", "thumb", "fanart", "nfo", "subtitle"} {
		a, ok := byKind[wantKind]
		if !ok || a.Status != "present" || a.LocalPath == "" || a.CloudFileID == "" {
			t.Fatalf("missing or incomplete %s media_asset: %+v (all=%+v)", wantKind, a, assets)
		}
	}

	files, err := database.ListMediaFiles(context.Background(), mi.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundSub := false
	for _, f := range files {
		if f.Kind == "subtitle" && f.StorageFileID != "" && f.Size > 0 {
			foundSub = true
		}
	}
	if !foundSub {
		t.Fatalf("expected subtitle identity in media_files, got %+v", files)
	}
}
