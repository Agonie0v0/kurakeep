package actor

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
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
	// Default providers are [gfriends, javbus], so AVBASE requires explicit opt-in.
	resAVDefault, err := svc.ScrapeActorAvatar(ctx, aAV.ID, nil, false)
	if err != nil || !resAVDefault.OK || resAVDefault.Matched {
		t.Fatalf("expected default providers to skip AVBASE, got res=%+v err=%v", resAVDefault, err)
	}
	resAV, err := svc.ScrapeActorAvatar(ctx, aAV.ID, []string{AvatarProviderGfriends, AvatarProviderAVBASE, AvatarProviderJAVBUS}, false)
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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func mockHTTPResponse(status int, contentType string, body []byte) *http.Response {
	h := make(http.Header)
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	return &http.Response{
		StatusCode:    status,
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
	}
}

func TestGfriendsTransient503RetryDualMirrorAndTop3Fallback(t *testing.T) {
	origDelays := avatarRetryDelays
	avatarRetryDelays = []time.Duration{5 * time.Millisecond, 10 * time.Millisecond}
	t.Cleanup(func() { avatarRetryDelays = origDelays })

	var (
		retryAttempts atomic.Int32
		jsdelivrHits  atomic.Int32
		rawHits       atomic.Int32
		mu            sync.Mutex
		triedPaths    []string
	)

	filetreeBytes, _ := json.Marshal(map[string]any{
		"Content": map[string]any{
			"StudioA": map[string]string{
				"白峰ミウ.jpg": "AI-Fix-白峰ミウ.jpg?t=300",
				"重试女优.jpg": "AI-Fix-重试女优.jpg?t=300",
			},
			"StudioB": map[string]string{
				"白峰ミウ.jpg": "AI-Fix-白峰ミウ.jpg?t=200",
			},
			"StudioC": map[string]string{
				"白峰ミウ.jpg": "AI-Fix-白峰ミウ.jpg?t=100",
			},
		},
	})

	svc, _, _ := openTestService(t, newFakeEmbyClient())
	svc.SetAvatarHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			u := req.URL.String()
			mu.Lock()
			triedPaths = append(triedPaths, u)
			mu.Unlock()

			switch {
			// Filetree: jsDelivr fails with 503 -> falls back to raw.githubusercontent.com
			case u == defaultGfriendsJSDelivrTreeURL:
				jsdelivrHits.Add(1)
				return mockHTTPResponse(http.StatusServiceUnavailable, "text/plain", []byte("503")), nil
			case u == defaultGfriendsRawHost+defaultGfriendsTreePath:
				rawHits.Add(1)
				return mockHTTPResponse(http.StatusOK, "application/json", filetreeBytes), nil

			// 重试女优: fails twice with 503 on jsDelivr, succeeds on 3rd attempt (same mirror, no fallback needed!)
			case strings.Contains(u, "cdn.jsdelivr.net") && strings.Contains(u, url.PathEscape("AI-Fix-重试女优.jpg")):
				if retryAttempts.Add(1) <= 2 {
					return mockHTTPResponse(http.StatusServiceUnavailable, "text/plain", []byte("Backend.max_conn reached")), nil
				}
				return mockHTTPResponse(http.StatusOK, "image/jpeg", testJPEGBytes), nil

			// 白峰ミウ: StudioA returns 403 on both mirrors, StudioB returns 404 on both mirrors,
			// StudioC returns 403 on jsDelivr and 200 on raw.githubusercontent.com!
			case strings.Contains(u, "/StudioA/"):
				return mockHTTPResponse(http.StatusForbidden, "text/plain", []byte("403")), nil
			case strings.Contains(u, "/StudioB/"):
				return mockHTTPResponse(http.StatusNotFound, "text/plain", []byte("404")), nil
			case strings.Contains(u, "/StudioC/") && strings.Contains(u, "cdn.jsdelivr.net"):
				return mockHTTPResponse(http.StatusForbidden, "text/plain", []byte("403")), nil
			case strings.Contains(u, "/StudioC/") && strings.Contains(u, "raw.githubusercontent.com"):
				return mockHTTPResponse(http.StatusOK, "image/jpeg", testJPEGBytes), nil
			default:
				return mockHTTPResponse(http.StatusNotFound, "text/plain", []byte("not found")), nil
			}
		}),
	})

	ctx := context.Background()
	aRetry, _ := svc.UpsertActor(ctx, ActorInput{Name: "重试女优"})
	resRetry, err := svc.ScrapeActorAvatar(ctx, aRetry.ID, []string{AvatarProviderGfriends}, false)
	if err != nil || !resRetry.Matched {
		t.Fatalf("expected 503 retry to succeed, res=%+v err=%v", resRetry, err)
	}
	if retryAttempts.Load() != 3 {
		t.Fatalf("expected 3 attempts (2 retries) for 503 image, got %d", retryAttempts.Load())
	}
	if jsdelivrHits.Load() == 0 || rawHits.Load() != 1 {
		t.Fatalf("expected jsDelivr -> raw Filetree fallback, got jsdelivr=%d raw=%d", jsdelivrHits.Load(), rawHits.Load())
	}

	aTop3, _ := svc.UpsertActor(ctx, ActorInput{Name: "白峰ミウ"})
	resTop3, err := svc.ScrapeActorAvatar(ctx, aTop3.ID, []string{AvatarProviderGfriends}, false)
	if err != nil || !resTop3.Matched {
		t.Fatalf("expected Top-3 studio + mirror fallback to succeed, res=%+v err=%v", resTop3, err)
	}
	if !strings.Contains(resTop3.AvatarURL, "raw.githubusercontent.com") || !strings.Contains(resTop3.AvatarURL, "/StudioC/") {
		t.Fatalf("expected StudioC on raw mirror, got %q", resTop3.AvatarURL)
	}
}

func TestJAVBUSSearchstarExcludesButtonBadgeText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/searchstar/"):
			name, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/searchstar/"))
			switch name {
			case "白峰ミウ":
				_, _ = w.Write([]byte(`<html><body>
					<a class="avatar-box text-center" href="https://www.javbus.com/star/wyw">
						<div class="photo-frame"><img src="/pics/actress/wyw_a.jpg" title="白峰ミウ"></div>
						<div class="photo-info"><span class="mleft">白峰ミウ<button class="btn btn-xs btn-info" disabled="disabled">有碼</button></span></div>
					</a>
				</body></html>`))
			case "无Title女优":
				_, _ = w.Write([]byte(`<html><body>
					<a class="avatar-box text-center" href="https://www.javbus.com/star/notitle">
						<div class="photo-frame"><img src="/pics/actress/notitle_a.jpg"></div>
						<div class="photo-info"><span class="mleft">无Title女优<button class="btn btn-xs btn-info" disabled="disabled">有碼</button></span></div>
					</a>
				</body></html>`))
			default:
				http.NotFound(w, r)
			}
		case r.URL.Path == "/pics/actress/wyw_a.jpg", r.URL.Path == "/pics/actress/notitle_a.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPEGBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	svc, _, _ := openTestService(t, newFakeEmbyClient())
	svc.SetAvatarScraperEndpoints(AvatarScraperEndpoints{
		JAVBUSBaseURL: srv.URL,
		AllowLoopback: true,
	})
	ctx := context.Background()

	a1, _ := svc.UpsertActor(ctx, ActorInput{Name: "白峰ミウ"})
	res1, err := svc.ScrapeActorAvatar(ctx, a1.ID, []string{AvatarProviderJAVBUS}, false)
	if err != nil || !res1.Matched || res1.Provider != AvatarProviderJAVBUS || !strings.HasSuffix(res1.AvatarURL, "/pics/actress/wyw_a.jpg") {
		t.Fatalf("JAVBUS 白峰ミウ match failed: res=%+v err=%v", res1, err)
	}

	a2, _ := svc.UpsertActor(ctx, ActorInput{Name: "无Title女优"})
	res2, err := svc.ScrapeActorAvatar(ctx, a2.ID, []string{AvatarProviderJAVBUS}, false)
	if err != nil || !res2.Matched || !strings.HasSuffix(res2.AvatarURL, "/pics/actress/notitle_a.jpg") {
		t.Fatalf("JAVBUS span button exclusion match failed: res=%+v err=%v", res2, err)
	}
}

func TestAvatarScraperSkipsKnownMaleActorsAndCircuitBreaks403(t *testing.T) {
	var (
		avbaseHits   atomic.Int32
		upstreamHits atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		switch {
		case r.URL.Path == "/Filetree.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Content":{}}`))
		case r.URL.Path == "/talents":
			avbaseHits.Add(1)
			http.Error(w, "forbidden", http.StatusForbidden)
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

	male, _ := svc.UpsertActor(ctx, ActorInput{Name: "貞松大輔"})
	if !male.IsMaleCandidate {
		t.Fatalf("expected IsMaleCandidate=true for 貞松大輔")
	}
	f1, _ := svc.UpsertActor(ctx, ActorInput{Name: "未收录女优A"})
	f2, _ := svc.UpsertActor(ctx, ActorInput{Name: "未收录女优B"})
	if f1.IsMaleCandidate || f2.IsMaleCandidate {
		t.Fatalf("expected IsMaleCandidate=false for actresses")
	}

	// 1. Single scrape for male actor skips upstream immediately.
	resMale, err := svc.ScrapeActorAvatar(ctx, male.ID, nil, true)
	if err != nil || !resMale.OK || resMale.Matched || !strings.Contains(resMale.Message, "男优名录") {
		t.Fatalf("unexpected male single scrape result: %+v err=%v", resMale, err)
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("expected 0 upstream hits for male actor, got %d", upstreamHits.Load())
	}

	// 2. EnsureActorsAvatars / EnsureActorsAvatarsAsync skip known male actors (do not create DB records).
	thumbs := svc.EnsureActorsAvatars(ctx, []string{"結城結弦"}, map[string]string{"結城結弦": srv.URL + "/hint.jpg"})
	if len(thumbs) != 0 {
		t.Fatalf("expected nil/empty thumbs for male actor, got %+v", thumbs)
	}
	if _, err := database.GetActorByName(ctx, "結城結弦"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("male actor should not be created in DB by EnsureActorsAvatars, err=%v", err)
	}
	thumbsAsync := svc.EnsureActorsAvatarsAsync(context.Background(), ctx, []string{"小田切ジュン"}, map[string]string{"小田切ジュン": srv.URL + "/hint.jpg"})
	svc.WaitBackgroundAvatars()
	if len(thumbsAsync) != 0 {
		t.Fatalf("expected nil/empty thumbs from EnsureActorsAvatarsAsync for male actor, got %+v", thumbsAsync)
	}
	if _, err := database.GetActorByName(ctx, "小田切ジュン"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("male actor should not be created in DB by EnsureActorsAvatarsAsync, err=%v", err)
	}

	// 3. Batch scrape skips male actor (Total=2, not 3), trips AVBASE 403 circuit breaker once,
	// and classifies actresses as NotFound (Failed=0) because Gfriends completed cleanly!
	st, err := svc.StartAvatarScrape(ctx, ActorAvatarScrapeOptions{
		Providers: []string{AvatarProviderGfriends, AvatarProviderAVBASE},
	})
	if err != nil {
		t.Fatalf("StartAvatarScrape: %v", err)
	}
	if st.Total != 2 {
		t.Fatalf("expected Total=2 (skipping male actor), got %d", st.Total)
	}
	if err := svc.WaitAvatarScrape(ctx); err != nil {
		t.Fatal(err)
	}
	done := svc.GetAvatarScrapeStatus()
	if done.Done != 2 || done.NotFound != 2 || done.Failed != 0 {
		t.Fatalf("expected Done=2 NotFound=2 Failed=0, got %+v", done)
	}
	if avbaseHits.Load() != 1 {
		t.Fatalf("expected AVBASE called exactly once before 403 circuit breaker, got %d", avbaseHits.Load())
	}
	if len(done.Errors) != 1 || !strings.Contains(done.Errors[0], "AVBASE 返回 HTTP 403") {
		t.Fatalf("expected exactly 1 AVBASE 403 warning, got %v", done.Errors)
	}
}

func TestBatchDeleteActorsCleansMediaAndNFOWithoutResurrection(t *testing.T) {
	svc, database, _ := openTestService(t, newFakeEmbyClient())
	ctx := context.Background()

	rootDir := t.TempDir()
	movieDir := filepath.Join(rootDir, "SSIS-666")
	if err := os.MkdirAll(movieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initialNFO := `<movie><title>测试作品</title><actor><name>白峰ミウ</name><thumb>https://img.example/miu.jpg</thumb></actor><actor><name>貞松大輔</name></actor></movie>`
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

	// Simulate pre-existing legacy DB rows containing both an actress and a male actor.
	actress, err := svc.UpsertActor(ctx, ActorInput{Name: "白峰ミウ", AvatarURL: "https://img.example/miu.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	male, err := svc.UpsertActor(ctx, ActorInput{Name: "貞松大輔"})
	if err != nil {
		t.Fatal(err)
	}

	item := &db.MediaItem{
		ItemKey:      db.CanonicalMediaItemKeyForScope(scope, "/SSIS-666", "jav:SSIS-666"),
		CategoryID:   "jav",
		Number:       "SSIS-666",
		Title:        "测试作品",
		Actors:       []string{"白峰ミウ", "貞松大輔"},
		TargetDir:    "/SSIS-666",
		TargetDirID:  "/SSIS-666",
		StorageScope: scope,
		NFOXML:       initialNFO,
	}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := database.SetMediaActors(ctx, item.ID, []db.MediaActorLink{
		{ActorID: actress.ID, Name: "白峰ミウ", SortOrder: 0},
		{ActorID: male.ID, Name: "貞松大輔", SortOrder: 1},
	}); err != nil {
		t.Fatal(err)
	}

	res, err := svc.BatchDeleteActors(ctx, []int64{male.ID, male.ID, 99999}, true)
	if err != nil {
		t.Fatalf("BatchDeleteActors: %v", err)
	}
	if res.Deleted != 1 || res.AffectedMovies != 1 || res.NFOSynced != 1 {
		t.Fatalf("unexpected BatchDeleteResult: %+v", res)
	}

	// Male actor must be gone from actors table.
	if _, err := database.GetActor(ctx, male.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected deleted male actor gone, err=%v", err)
	}
	// media_items.actors_json must retain 白峰ミウ and drop 貞松大輔.
	reloaded, err := database.GetMediaItem(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reloaded.Actors, []string{"白峰ミウ"}) {
		t.Fatalf("media_items.actors_json mismatch after batch delete: %v", reloaded.Actors)
	}
	// movie.nfo must retain 白峰ミウ and drop 貞松大輔.
	nfoRaw, err := os.ReadFile(filepath.Join(movieDir, "movie.nfo"))
	if err != nil {
		t.Fatal(err)
	}
	nfoStr := string(nfoRaw)
	if strings.Contains(nfoStr, "貞松大輔") || !strings.Contains(nfoStr, "白峰ミウ") {
		t.Fatalf("unexpected NFO after batch delete:\n%s", nfoStr)
	}

	// Even if a stale movie still contains a known male actor, SyncFromLibrary must never resurrect it.
	staleItem := &db.MediaItem{
		ItemKey: "test:ssis-667",
		Number:  "SSIS-667",
		Title:   "历史作品",
		Actors:  []string{"白峰ミウ", "貞松大輔", "結城結弦"},
	}
	if err := database.UpsertMediaItem(ctx, staleItem); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SyncFromLibrary(ctx); err != nil {
		t.Fatalf("SyncFromLibrary: %v", err)
	}
	for _, maleName := range []string{"貞松大輔", "結城結弦"} {
		if _, err := database.GetActorByName(ctx, maleName); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("SyncFromLibrary resurrected male actor %q: err=%v", maleName, err)
		}
	}
}

func TestAvatarScrapeAutoPushToEmbyBatchSingleAndEnsure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Filetree.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Content":{"S1":{
				"PushBatchA.jpg":"AI-Fix-PushBatchA.jpg?t=10",
				"PushBatchB.jpg":"AI-Fix-PushBatchB.jpg?t=10",
				"PushSingle.jpg":"AI-Fix-PushSingle.jpg?t=10",
				"PushEnsure.jpg":"AI-Fix-PushEnsure.jpg?t=10"
			}}}`))
		case "/Content/S1/AI-Fix-PushBatchA.jpg",
			"/Content/S1/AI-Fix-PushBatchB.jpg",
			"/Content/S1/AI-Fix-PushSingle.jpg",
			"/Content/S1/AI-Fix-PushEnsure.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPEGBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	fake := newFakeEmbyClient()
	svc, _, _ := openTestService(t, fake)
	svc.SetAvatarScraperEndpoints(AvatarScraperEndpoints{
		GfriendsTreeURL:    srv.URL + "/Filetree.json",
		GfriendsContentURL: srv.URL + "/Content",
		AllowLoopback:      true,
	})
	ctx := context.Background()

	// Seed actors: PushBatchA lacks Primary image in Emby; PushBatchB already has Primary image in Emby.
	aBatchA, _ := svc.UpsertActor(ctx, ActorInput{Name: "PushBatchA"})
	aBatchB, _ := svc.UpsertActor(ctx, ActorInput{Name: "PushBatchB"})
	aSingle, _ := svc.UpsertActor(ctx, ActorInput{Name: "PushSingle"})

	fake.personsByName["PushBatchA"] = &emby.Person{ID: "ep-ba", Name: "PushBatchA", HasPrimaryImage: false}
	fake.personsByName["PushBatchB"] = &emby.Person{ID: "ep-bb", Name: "PushBatchB", HasPrimaryImage: true}
	fake.personsByName["PushSingle"] = &emby.Person{ID: "ep-sg", Name: "PushSingle", HasPrimaryImage: false}
	fake.personsByName["PushEnsure"] = &emby.Person{ID: "ep-en", Name: "PushEnsure", HasPrimaryImage: false}

	// 1. Batch scrape with OnlyMissing=true & PushToEmby=true -> pushes PushBatchA only (PushBatchB already has image in Emby).
	onlyMissing := true
	if _, err := svc.StartAvatarScrape(ctx, ActorAvatarScrapeOptions{
		OnlyMissing: &onlyMissing,
		Providers:   []string{AvatarProviderGfriends},
		ActorIDs:    []int64{aBatchA.ID, aBatchB.ID},
		PushToEmby:  true,
	}); err != nil {
		t.Fatalf("StartAvatarScrape PushToEmby: %v", err)
	}
	if err := svc.WaitAvatarScrape(ctx); err != nil {
		t.Fatal(err)
	}
	st := svc.GetAvatarScrapeStatus()
	if st.Scraped != 2 || st.EmbyPushed != 1 {
		t.Fatalf("expected Scraped=2 EmbyPushed=1, got %+v", st)
	}
	if !slices.Equal(fake.uploadedImages["ep-ba"], testJPEGBytes) {
		t.Fatalf("expected ep-ba uploaded to Emby")
	}
	if _, ok := fake.uploadedImages["ep-bb"]; ok {
		t.Fatalf("OnlyMissing=true should not overwrite existing Emby image for ep-bb")
	}

	// 2. Batch scrape with OnlyMissing=false & PushToEmby=true -> force overwrites PushBatchB in Emby!
	onlyMissingFalse := false
	if _, err := svc.StartAvatarScrape(ctx, ActorAvatarScrapeOptions{
		OnlyMissing: &onlyMissingFalse,
		Providers:   []string{AvatarProviderGfriends},
		ActorIDs:    []int64{aBatchB.ID},
		PushToEmby:  true,
	}); err != nil {
		t.Fatalf("StartAvatarScrape force PushToEmby: %v", err)
	}
	if err := svc.WaitAvatarScrape(ctx); err != nil {
		t.Fatal(err)
	}
	st2 := svc.GetAvatarScrapeStatus()
	if st2.Scraped != 1 || st2.EmbyPushed != 1 || !slices.Equal(fake.uploadedImages["ep-bb"], testJPEGBytes) {
		t.Fatalf("expected force overwrite push for ep-bb, status=%+v", st2)
	}

	// 3. Single scrape with PushToEmby=true uploads and updates actor EmbySyncStatus.
	resSingle, err := svc.ScrapeActorAvatarWithOptions(ctx, aSingle.ID, []string{AvatarProviderGfriends}, true, true)
	if err != nil {
		t.Fatalf("ScrapeActorAvatarWithOptions: %v", err)
	}
	if !resSingle.Matched || !resSingle.EmbyPushed || resSingle.Actor == nil || resSingle.Actor.EmbySyncStatus != "synced" || resSingle.Actor.EmbyPersonID != "ep-sg" {
		t.Fatalf("unexpected single scrape push result: %+v", resSingle)
	}
	if !slices.Equal(fake.uploadedImages["ep-sg"], testJPEGBytes) {
		t.Fatalf("expected ep-sg uploaded to Emby")
	}

	// 4. EnsureActorsAvatars best-effort pushes newly downloaded portrait to Emby.
	thumbs := svc.EnsureActorsAvatars(ctx, []string{"PushEnsure"}, nil)
	if len(thumbs) != 1 || !slices.Equal(fake.uploadedImages["ep-en"], testJPEGBytes) {
		t.Fatalf("expected EnsureActorsAvatars to push newly cached avatar to Emby, thumbs=%+v uploaded=%d", thumbs, len(fake.uploadedImages["ep-en"]))
	}
}

func TestBatchDeleteActorsBlacklistAndPermanentSkip(t *testing.T) {
	var upstreamHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		if r.URL.Path == "/Filetree.json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Content":{"S1":{"黑名单路人.jpg":"AI-Fix-黑名单路人.jpg?t=1","正常女优.jpg":"AI-Fix-正常女优.jpg?t=1"}}}`))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/Content/S1/") {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testJPEGBytes)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	svc, database, _ := openTestService(t, newFakeEmbyClient())
	svc.SetAvatarScraperEndpoints(AvatarScraperEndpoints{
		GfriendsTreeURL:    srv.URL + "/Filetree.json",
		GfriendsContentURL: srv.URL + "/Content",
		AllowLoopback:      true,
	})
	ctx := context.Background()

	blacklistedActor, err := svc.UpsertActor(ctx, ActorInput{Name: "黑名单路人"})
	if err != nil {
		t.Fatal(err)
	}
	normalActor, err := svc.UpsertActor(ctx, ActorInput{Name: "正常女优"})
	if err != nil {
		t.Fatal(err)
	}

	item := &db.MediaItem{
		ItemKey: "test:blacklist-001",
		Number:  "SSIS-888",
		Title:   "黑名单测试",
		Actors:  []string{"正常女优", "黑名单路人"},
	}
	if err := database.UpsertMediaItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := database.SetMediaActors(ctx, item.ID, []db.MediaActorLink{
		{ActorID: normalActor.ID, Name: "正常女优", SortOrder: 0},
		{ActorID: blacklistedActor.ID, Name: "黑名单路人", SortOrder: 1},
	}); err != nil {
		t.Fatal(err)
	}

	res, err := svc.BatchDeleteActorsWithOptions(ctx, []int64{blacklistedActor.ID}, true, true)
	if err != nil {
		t.Fatalf("BatchDeleteActorsWithOptions: %v", err)
	}
	if res.Deleted != 1 || res.Blacklisted != 1 || res.AffectedMovies != 1 {
		t.Fatalf("unexpected BatchDeleteResult: %+v", res)
	}

	cfg, err := database.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cfg.Scraper.ActorBlacklist, "黑名单路人") {
		t.Fatalf("expected 黑名单路人 persisted in cfg.Scraper.ActorBlacklist, got %v", cfg.Scraper.ActorBlacklist)
	}

	// Even if another movie still lists "黑名单路人", SyncFromLibrary MUST skip it permanently.
	stale := &db.MediaItem{
		ItemKey: "test:blacklist-002",
		Number:  "SSIS-889",
		Title:   "历史残余",
		Actors:  []string{"正常女优", "黑名单路人"},
	}
	if err := database.UpsertMediaItem(ctx, stale); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SyncFromLibrary(ctx); err != nil {
		t.Fatalf("SyncFromLibrary: %v", err)
	}
	if _, err := database.GetActorByName(ctx, "黑名单路人"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("SyncFromLibrary resurrected blacklisted actor: err=%v", err)
	}

	// EnsureActorsAvatars & EnsureActorsAvatarsAsync MUST skip blacklisted actor without creating DB row or hitting upstream.
	if thumbs := svc.EnsureActorsAvatars(ctx, []string{"黑名单路人"}, map[string]string{"黑名单路人": srv.URL + "/hint.jpg"}); len(thumbs) != 0 {
		t.Fatalf("expected empty thumbs for blacklisted actor, got %+v", thumbs)
	}
	if thumbsAsync := svc.EnsureActorsAvatarsAsync(context.Background(), ctx, []string{"黑名单路人"}, nil); len(thumbsAsync) != 0 {
		t.Fatalf("expected empty async thumbs for blacklisted actor, got %+v", thumbsAsync)
	}
	svc.WaitBackgroundAvatars()
	if _, err := database.GetActorByName(ctx, "黑名单路人"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("EnsureActorsAvatars created DB row for blacklisted actor: err=%v", err)
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("expected 0 upstream requests for blacklisted actor, got %d", upstreamHits.Load())
	}

	// Even if a blacklisted actor manually exists in DB, StartAvatarScrape MUST skip it.
	readded, err := svc.UpsertActor(ctx, ActorInput{Name: "黑名单路人"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := svc.StartAvatarScrape(ctx, ActorAvatarScrapeOptions{
		ActorIDs:  []int64{readded.ID, normalActor.ID},
		Providers: []string{AvatarProviderGfriends},
	})
	if err != nil {
		t.Fatalf("StartAvatarScrape: %v", err)
	}
	if st.Total != 1 {
		t.Fatalf("expected StartAvatarScrape Total=1 (skipping blacklisted actor), got %+v", st)
	}
	if err := svc.WaitAvatarScrape(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestIsKnownActressInCacheNoNetwork(t *testing.T) {
	svc, _, dir := openTestService(t, newFakeEmbyClient())

	var networkCalls atomic.Int32
	svc.SetAvatarHTTPClient(&http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			networkCalls.Add(1)
			return nil, errors.New("network access forbidden in IsKnownActressInCache")
		}),
	})

	// Before any local gfriends_filetree.json exists -> returns false with 0 network calls.
	if svc.IsKnownActressInCache("三上悠亜") {
		t.Fatal("expected false when local gfriends cache does not exist")
	}

	// Seed local disk cache directly without any network fetch.
	diskPath := filepath.Join(dir, "actors", "gfriends_filetree.json")
	if err := os.MkdirAll(filepath.Dir(diskPath), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := `{"Content":{"S1":{"三上悠亜.jpg":"AI-Fix-三上悠亜.jpg?t=100","河北 彩花.jpg":"AI-Fix-河北彩花.jpg?t=200","貞松大輔.jpg":"貞松大輔.jpg?t=1"}}}`
	if err := os.WriteFile(diskPath, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}

	if !svc.IsKnownActressInCache("三上悠亜") {
		t.Fatal("expected true for 三上悠亜 from local gfriends cache")
	}
	if !svc.IsKnownActressInCache("河北彩花") {
		t.Fatal("expected true for compact-key match 河北彩花 from local gfriends cache")
	}
	if svc.IsKnownActressInCache("貞松大輔") {
		t.Fatal("expected false for known JAV male actor 貞松大輔 even if present in cache file")
	}
	if svc.IsKnownActressInCache("未知路人XYZ") {
		t.Fatal("expected false for unknown actress")
	}
	if networkCalls.Load() != 0 {
		t.Fatalf("IsKnownActressInCache MUST NOT make any network requests, got %d", networkCalls.Load())
	}
}
