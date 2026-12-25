package actor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

var (
	testJPEGBytes = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0xFF, 0xD9}
	testPNGBytes  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0, 0, 0, 13, 'I', 'H', 'D', 'R'}
)

func TestGfriendsFiletreeCacheAIFixPriorityAliasAndMirror(t *testing.T) {
	var treeHits atomic.Int32
	var requestedImagePaths []string
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/gfriends/gfriends/master/Filetree.json":
			treeHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Content": map[string]any{
					"StudioOld": map[string]string{
						"三上悠亜.jpg": "三上悠亜.jpg?t=1700000999",
					},
					"S1 NO.1 STYLE": map[string]string{
						"三上悠亜.jpg": "AI-Fix-三上悠亜.jpg?t=1700000100",
						"河北 彩花.jpg": "AI-Fix-河北彩花.jpg?t=1700000500",
					},
					"Moodyz": map[string]string{
						"三上悠亜.jpg": "AI-Fix-三上悠亜.jpg?t=1700000800",
					},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/gfriends/gfriends/master/Content/"):
			mu.Lock()
			requestedImagePaths = append(requestedImagePaths, r.URL.RequestURI())
			mu.Unlock()
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPEGBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	database, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	cfg := config.DefaultConfig()
	cfg.Subtitle.GitHubRawBaseURL = srv.URL + "/"

	svc := New(
		database,
		func(context.Context) (config.AppConfig, error) { return cfg, nil },
		func(config.AppConfig) EmbyClient { return newFakeEmbyClient() },
		dir,
	)
	svc.SetAvatarScraperEndpoints(AvatarScraperEndpoints{AllowLoopback: true})

	ctx := context.Background()
	// Actor whose primary name is Chinese alias; Gfriends matches via alias "三上悠亜".
	a1, err := svc.UpsertActor(ctx, ActorInput{
		Name:    "鬼頭桃菜",
		Aliases: []string{"三上悠亜"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Actor matched via compact key ("河北彩花" vs "河北 彩花.jpg").
	a2, err := svc.UpsertActor(ctx, ActorInput{Name: "河北彩花"})
	if err != nil {
		t.Fatal(err)
	}

	res1, err := svc.ScrapeActorAvatar(ctx, a1.ID, []string{AvatarProviderGfriends}, false)
	if err != nil {
		t.Fatalf("ScrapeActorAvatar a1: %v", err)
	}
	if !res1.OK || !res1.Matched || res1.Provider != AvatarProviderGfriends {
		t.Fatalf("unexpected res1: %+v", res1)
	}
	// Must pick Moodyz AI-Fix with larger t=1700000800 over StudioOld non-AI-Fix (t=1700000999) and S1 AI-Fix (t=1700000100).
	if !strings.Contains(res1.AvatarURL, "/Content/Moodyz/AI-Fix-") || !strings.HasSuffix(res1.AvatarURL, "?t=1700000800") {
		t.Fatalf("expected Moodyz AI-Fix ?t=1700000800, got %q", res1.AvatarURL)
	}
	if res1.Actor == nil || res1.Actor.AvatarCache == "" {
		t.Fatalf("expected avatar_cache populated on actor detail: %+v", res1.Actor)
	}
	if _, err := os.Stat(svc.ResolveAvatarPath(a1.ID, res1.Actor.AvatarCache)); err != nil {
		t.Fatalf("cached avatar file missing: %v", err)
	}

	// Second call for a2 should hit in-memory index cache (treeHits stays 1) and properly escape company spaces.
	res2, err := svc.ScrapeActorAvatar(ctx, a2.ID, []string{AvatarProviderGfriends}, false)
	if err != nil {
		t.Fatalf("ScrapeActorAvatar a2: %v", err)
	}
	if !res2.Matched || !strings.Contains(res2.AvatarURL, url.PathEscape("S1 NO.1 STYLE")) || !strings.HasSuffix(res2.AvatarURL, "?t=1700000500") {
		t.Fatalf("unexpected res2: %+v", res2)
	}
	if treeHits.Load() != 1 {
		t.Fatalf("expected 1 Filetree.json fetch due to memory cache, got %d", treeHits.Load())
	}

	// Verify disk cache file exists and a fresh Service instance reuses it without hitting HTTP.
	diskPath := filepath.Join(dir, "actors", "gfriends_filetree.json")
	if st, err := os.Stat(diskPath); err != nil || st.Size() == 0 {
		t.Fatalf("expected gfriends disk cache at %s, err=%v", diskPath, err)
	}
	svc2 := New(
		database,
		func(context.Context) (config.AppConfig, error) { return cfg, nil },
		func(config.AppConfig) EmbyClient { return newFakeEmbyClient() },
		dir,
	)
	svc2.SetAvatarScraperEndpoints(AvatarScraperEndpoints{AllowLoopback: true})
	resForce, err := svc2.ScrapeActorAvatar(ctx, a1.ID, []string{AvatarProviderGfriends}, true)
	if err != nil || !resForce.Matched {
		t.Fatalf("svc2 force scrape failed: res=%+v err=%v", resForce, err)
	}
	if treeHits.Load() != 1 {
		t.Fatalf("expected disk cache reuse with still 1 HTTP fetch, got %d", treeHits.Load())
	}
}

func TestAvatarScraperFallbackAVBASEAndJAVBUSAndMiss(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/Filetree.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Content":{}}`))
		case r.URL.Path == "/talents":
			q := r.URL.Query().Get("q")
			if q == "新人AVBASE" {
				_, _ = w.Write([]byte(`<html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"talents":[
					{"name":"其他女优","image_url":"/img/other.jpg"},
					{"primary":{"name":"新人AVBASE","image_url":"/img/avbase-new.png"}}
				]}}}</script></body></html>`))
				return
			}
			_, _ = w.Write([]byte(`<html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"talents":[]}}}</script></body></html>`))
		case strings.HasPrefix(r.URL.Path, "/searchstar/"):
			name, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/searchstar/"))
			switch name {
			case "兜底JAVBUS":
				_, _ = w.Write([]byte(`<html><body>
					<a class="avatar-box"><div class="photo-frame"><img src="/pics/actress/nowprinting.gif" title="兜底JAVBUS"></div><span>兜底JAVBUS</span></a>
					<a class="avatar-box"><div class="photo-frame"><img src="/pics/actress/real-jb.jpg" title="兜底JAVBUS"></div><span>兜底JAVBUS</span></a>
				</body></html>`))
			case "仅占位图":
				_, _ = w.Write([]byte(`<html><body>
					<a class="avatar-box"><div class="photo-frame"><img src="/pics/actress/nowprinting.gif" title="仅占位图"></div><span>仅占位图</span></a>
				</body></html>`))
			default:
				http.NotFound(w, r)
			}
		case r.URL.Path == "/img/avbase-new.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(testPNGBytes)
		case r.URL.Path == "/pics/actress/real-jb.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPEGBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	svc, _, _ := openTestService(t, newFakeEmbyClient())
	svc.SetAvatarScraperEndpoints(AvatarScraperEndpoints{
		GfriendsTreeURL:    srv.URL + "/Filetree.json",
		GfriendsContentURL: srv.URL + "/Content",
		AVBASEBaseURL:      srv.URL,
		JAVBUSBaseURL:      srv.URL,
		AllowLoopback:      true,
	})
	ctx := context.Background()

	aAV, _ := svc.UpsertActor(ctx, ActorInput{Name: "新人AVBASE"})
	resAV, err := svc.ScrapeActorAvatar(ctx, aAV.ID, nil, false)
	if err != nil || !resAV.Matched || resAV.Provider != AvatarProviderAVBASE || resAV.AvatarURL != srv.URL+"/img/avbase-new.png" {
		t.Fatalf("AVBASE fallback mismatch: res=%+v err=%v", resAV, err)
	}

	aJB, _ := svc.UpsertActor(ctx, ActorInput{Name: "兜底JAVBUS"})
	resJB, err := svc.ScrapeActorAvatar(ctx, aJB.ID, nil, false)
	if err != nil || !resJB.Matched || resJB.Provider != AvatarProviderJAVBUS || resJB.AvatarURL != srv.URL+"/pics/actress/real-jb.jpg" {
		t.Fatalf("JAVBUS fallback mismatch: res=%+v err=%v", resJB, err)
	}

	// Only placeholder -> Matched: false, no error.
	aMiss, _ := svc.UpsertActor(ctx, ActorInput{Name: "仅占位图"})
	resMiss, err := svc.ScrapeActorAvatar(ctx, aMiss.ID, nil, false)
	if err != nil || !resMiss.OK || resMiss.Matched {
		t.Fatalf("expected Matched=false without error, got res=%+v err=%v", resMiss, err)
	}
}

func TestStartAvatarScrapeProgressConcurrencyAndCancel(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var once sync.Once
	var imgCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/Filetree.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Content":{"S1":{
				"Actor1.jpg":"Actor1.jpg?t=1",
				"Actor2.jpg":"Actor2.jpg?t=1",
				"Actor3.jpg":"Actor3.jpg?t=1",
				"Actor4.jpg":"Actor4.jpg?t=1"
			}}}`))
		case strings.HasPrefix(r.URL.Path, "/Content/S1/"):
			if imgCalls.Add(1) == 1 {
				once.Do(func() { close(firstStarted) })
				<-releaseFirst
			}
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPEGBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	svc, _, _ := openTestService(t, newFakeEmbyClient())
	svc.SetAvatarScraperEndpoints(AvatarScraperEndpoints{
		GfriendsTreeURL:    srv.URL + "/Filetree.json",
		GfriendsContentURL: srv.URL + "/Content",
		AVBASEBaseURL:      srv.URL,
		JAVBUSBaseURL:      srv.URL,
		AllowLoopback:      true,
	})
	ctx := context.Background()

	for i := 1; i <= 4; i++ {
		if _, err := svc.UpsertActor(ctx, ActorInput{Name: fmt.Sprintf("Actor%d", i)}); err != nil {
			t.Fatal(err)
		}
	}

	st, err := svc.StartAvatarScrape(ctx, ActorAvatarScrapeOptions{
		Providers: []string{AvatarProviderGfriends},
	})
	if err != nil || !st.Running || st.Total != 4 {
		t.Fatalf("unexpected start status: %+v err=%v", st, err)
	}
	<-firstStarted

	// Concurrent start must fail with ErrAvatarScrapeRunning.
	if _, err := svc.StartAvatarScrape(ctx, ActorAvatarScrapeOptions{}); !errors.Is(err, ErrAvatarScrapeRunning) {
		t.Fatalf("expected ErrAvatarScrapeRunning, got %v", err)
	}

	svc.CancelAvatarScrape()
	close(releaseFirst)
	if err := svc.WaitAvatarScrape(ctx); err != nil {
		t.Fatalf("WaitAvatarScrape: %v", err)
	}

	afterCancel := svc.GetAvatarScrapeStatus()
	if afterCancel.Running || afterCancel.FinishedAt == 0 || afterCancel.Done >= 4 {
		t.Fatalf("expected partial canceled run, got %+v", afterCancel)
	}

	// Re-run with OnlyMissing=true -> finishes remaining actors.
	onlyMissing := true
	st2, err := svc.StartAvatarScrape(ctx, ActorAvatarScrapeOptions{
		OnlyMissing: &onlyMissing,
		Providers:   []string{AvatarProviderGfriends},
	})
	if err != nil {
		t.Fatalf("second StartAvatarScrape: %v", err)
	}
	if err := svc.WaitAvatarScrape(ctx); err != nil {
		t.Fatal(err)
	}
	done2 := svc.GetAvatarScrapeStatus()
	if done2.Running || done2.Scraped != st2.Total || done2.Failed != 0 {
		t.Fatalf("expected all remaining actors scraped, got %+v", done2)
	}
}

func TestEnsureActorsAvatarsHintsPriorityFallbackAndNonBlocking(t *testing.T) {
	var hintHits atomic.Int32
	var gfriendsHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hint/actorA.jpg":
			hintHits.Add(1)
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPEGBytes)
		case "/hint/bad.html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>not an image</html>"))
		case "/Filetree.json":
			gfriendsHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Content":{"S1":{"ActorB.jpg":"AI-Fix-ActorB.jpg?t=42"}}}`))
		case "/Content/S1/AI-Fix-ActorB.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPEGBytes)
		case "/slow-tree.json":
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	svc, database, _ := openTestService(t, newFakeEmbyClient())
	svc.SetAvatarScraperEndpoints(AvatarScraperEndpoints{
		GfriendsTreeURL:    srv.URL + "/Filetree.json",
		GfriendsContentURL: srv.URL + "/Content",
		AVBASEBaseURL:      srv.URL,
		JAVBUSBaseURL:      srv.URL,
		AllowLoopback:      true,
	})
	ctx := context.Background()

	// Pre-populate ActorCached with local cache + avatar_url -> should not hit network.
	cached, _ := svc.UpsertActor(ctx, ActorInput{
		Name:      "ActorCached",
		AvatarURL: "https://cached.example/existing.jpg",
	})
	_ = svc.writeActorAvatar(cached.ID, testJPEGBytes)
	adb, _ := database.GetActor(ctx, cached.ID)
	adb.AvatarCache = svc.actorAvatarRelPath(cached.ID)
	_ = database.UpsertActor(ctx, adb)

	res := svc.EnsureActorsAvatars(ctx, []string{"ActorCached", "ActorA", "ActorB", "ActorUnknown"}, map[string]string{
		"ActorA": srv.URL + "/hint/actorA.jpg",
		"ActorB": srv.URL + "/hint/bad.html", // invalid non-image -> falls back to gfriends!
	})

	if res[db.NormalizeActorName("ActorCached")] != "https://cached.example/existing.jpg" {
		t.Fatalf("ActorCached url mismatch: %+v", res)
	}
	if res[db.NormalizeActorName("ActorA")] != srv.URL+"/hint/actorA.jpg" {
		t.Fatalf("ActorA should use hint URL: %+v", res)
	}
	if !strings.Contains(res[db.NormalizeActorName("ActorB")], "/Content/S1/AI-Fix-ActorB.jpg?t=42") {
		t.Fatalf("ActorB should fall back to gfriends: %+v", res)
	}
	if _, ok := res[db.NormalizeActorName("ActorUnknown")]; ok {
		t.Fatalf("ActorUnknown should not have avatar URL: %+v", res)
	}
	if hintHits.Load() != 1 || gfriendsHits.Load() != 1 {
		t.Fatalf("expected hintHits=1 gfriendsHits=1, got %d %d", hintHits.Load(), gfriendsHits.Load())
	}

	// Verify canceled/short-deadline context swallows errors cleanly and returns quickly.
	svc.SetAvatarScraperEndpoints(AvatarScraperEndpoints{
		GfriendsTreeURL:    srv.URL + "/slow-tree.json",
		GfriendsContentURL: srv.URL + "/Content",
		AVBASEBaseURL:      srv.URL,
		JAVBUSBaseURL:      srv.URL,
		AllowLoopback:      true,
	})
	shortCtx, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	_ = svc.EnsureActorsAvatars(shortCtx, []string{"TimeoutActor"}, nil)
	if time.Since(start) > 1*time.Second {
		t.Fatalf("EnsureActorsAvatars blocked longer than parent deadline: %v", time.Since(start))
	}
}

func TestEnsureActorsAvatarsAsyncNonBlockingAndBackgroundCache(t *testing.T) {
	svc, database, _ := openTestService(t, newFakeEmbyClient())
	ctx := context.Background()

	var treeHits atomic.Int32
	var imgHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Filetree.json":
			treeHits.Add(1)
			time.Sleep(150 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Content":{"S1":{"AsyncActress.jpg":"AI-Fix-AsyncActress.jpg?t=100"}}}`))
		case "/Content/S1/AI-Fix-AsyncActress.jpg":
			imgHits.Add(1)
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPEGBytes)
		case "/hint/direct.jpg":
			imgHits.Add(1)
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPEGBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc.SetAvatarScraperEndpoints(AvatarScraperEndpoints{
		GfriendsTreeURL:    srv.URL + "/Filetree.json",
		GfriendsContentURL: srv.URL + "/Content",
		AVBASEBaseURL:      srv.URL,
		JAVBUSBaseURL:      srv.URL,
		AllowLoopback:      true,
	})

	bgCtx, bgCancel := context.WithCancel(context.Background())
	defer bgCancel()

	start := time.Now()
	res := svc.EnsureActorsAvatarsAsync(bgCtx, ctx, []string{"HintActress", "AsyncActress"}, map[string]string{
		"HintActress": srv.URL + "/hint/direct.jpg",
	})
	if elapsed := time.Since(start); elapsed >= 120*time.Millisecond {
		t.Fatalf("EnsureActorsAvatarsAsync should not block on slow upstream: %v", elapsed)
	}
	if res[db.NormalizeActorName("HintActress")] != srv.URL+"/hint/direct.jpg" {
		t.Fatalf("HintActress immediate thumb mismatch: %+v", res)
	}

	svc.WaitBackgroundAvatars()

	asyncActor, err := database.GetActorByName(ctx, "AsyncActress")
	if err != nil {
		t.Fatalf("GetActorByName(AsyncActress): %v", err)
	}
	if !strings.Contains(asyncActor.AvatarURL, "/Content/S1/AI-Fix-AsyncActress.jpg?t=100") || asyncActor.AvatarCache == "" {
		t.Fatalf("expected AsyncActress cached in background, got url=%q cache=%q", asyncActor.AvatarURL, asyncActor.AvatarCache)
	}
	hintActor, err := database.GetActorByName(ctx, "HintActress")
	if err != nil {
		t.Fatalf("GetActorByName(HintActress): %v", err)
	}
	if hintActor.AvatarCache == "" {
		t.Fatalf("expected HintActress cached in background")
	}
	if treeHits.Load() != 1 || imgHits.Load() != 2 {
		t.Fatalf("expected treeHits=1 imgHits=2, got %d %d", treeHits.Load(), imgHits.Load())
	}

	// Second call with cached Gfriends index returns thumb immediately even before network.
	res2 := svc.EnsureActorsAvatarsAsync(bgCtx, ctx, []string{"AsyncActress"}, nil)
	if !strings.Contains(res2[db.NormalizeActorName("AsyncActress")], "/Content/S1/AI-Fix-AsyncActress.jpg?t=100") {
		t.Fatalf("expected immediate cached thumb on second call, got %+v", res2)
	}
}

func TestNFOSyncPopulatesActorThumbFromDBWithoutOverwritingManualThumb(t *testing.T) {
	svc, database, _ := openTestService(t, newFakeEmbyClient())
	ctx := context.Background()

	rootDir := t.TempDir()
	movieDir := filepath.Join(rootDir, "SSIS-555")
	if err := os.MkdirAll(movieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initialNFO := `<movie><title>T</title><actor><name>OldA</name></actor><actor><name>ManualActor</name><thumb>https://manual.example/keep.jpg</thumb></actor></movie>`
	if err := os.WriteFile(filepath.Join(movieDir, "movie.nfo"), []byte(initialNFO), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendLocal
	cfg.LocalRoot = rootDir
	cfg.Artwork.Mode = config.ArtworkModeCloud
	cfg.Artwork.GenerateNFO = true
	if err := database.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	svc.loadConfig = database.LoadConfig
	lc, err := storage.NewLocalClient(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	scope := db.NormalizeStorageScope(storage.InstanceID(cfg, lc))

	a1, _ := svc.UpsertActor(ctx, ActorInput{Name: "OldA", AvatarURL: "https://db.example/olda.jpg"})
	_, _ = svc.UpsertActor(ctx, ActorInput{Name: "ManualActor", AvatarURL: "https://db.example/override-no.jpg"})

	item := &db.MediaItem{
		ItemKey:      db.CanonicalMediaItemKeyForScope(scope, "/SSIS-555", "jav:SSIS-555"),
		CategoryID:   "jav",
		Number:       "SSIS-555",
		Title:        "T",
		Actors:       []string{"OldA", "ManualActor"},
		TargetDir:    "/SSIS-555",
		TargetDirID:  "/SSIS-555",
		StorageScope: scope,
		NFOXML:       initialNFO,
	}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SyncFromLibrary(ctx); err != nil {
		t.Fatal(err)
	}

	// Rename OldA -> NewA (preserving AvatarURL) -> triggers NFO sync.
	view, err := svc.UpsertActor(ctx, ActorInput{ID: a1.ID, Name: "NewA", AvatarURL: "https://db.example/olda.jpg"})
	if err != nil || view.NFOSynced != 1 {
		t.Fatalf("rename sync failed: view=%+v err=%v", view, err)
	}
	updatedNFO, err := os.ReadFile(filepath.Join(movieDir, "movie.nfo"))
	if err != nil {
		t.Fatal(err)
	}
	xmlStr := string(updatedNFO)
	if !strings.Contains(xmlStr, "<thumb>https://db.example/olda.jpg</thumb>") {
		t.Fatalf("expected DB avatar_url written as <thumb> in NFO:\n%s", xmlStr)
	}
	if !strings.Contains(xmlStr, "<thumb>https://manual.example/keep.jpg</thumb>") {
		t.Fatalf("expected existing manual <thumb> preserved in NFO:\n%s", xmlStr)
	}
}
