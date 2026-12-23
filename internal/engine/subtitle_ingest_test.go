package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

type countingSubtitleSource struct {
	name         string
	results      []subtitle.Result
	content      []byte
	fname        string
	searchHits   atomic.Int32
	downloadHits atomic.Int32
}

func (m *countingSubtitleSource) Name() string { return m.name }

func (m *countingSubtitleSource) Search(context.Context, subtitle.Query) ([]subtitle.Result, error) {
	m.searchHits.Add(1)
	return m.results, nil
}

func (m *countingSubtitleSource) Download(context.Context, subtitle.Result) ([]byte, string, error) {
	m.downloadHits.Add(1)
	return m.content, m.fname, nil
}

func newMockSubtitleDeepLXServer(t *testing.T, failStatus int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failStatus >= 400 {
			http.Error(w, "translator error", failStatus)
			return
		}
		var req struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		lines := strings.Split(req.Text, "\n")
		for i, line := range lines {
			lines[i] = strings.ReplaceAll(line, "こんにちは世界", "你好世界")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 200,
			"data": strings.Join(lines, "\n"),
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSubtitleIngestSkipHardcodedSubToggle(t *testing.T) {
	now := time.Unix(1736000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)

	tests := []struct {
		name             string
		srcFile          string
		skipHardcodedSub bool
		wantSearchHits   int32
		wantDownloadHits int32
		wantSubName      string
	}{
		{
			name:             "skip_false_downloads_sub_for_hardcoded_C",
			srcFile:          "SSIS-001-C.mp4",
			skipHardcodedSub: false,
			wantSearchHits:   1,
			wantDownloadHits: 1,
			wantSubName:      "SSIS-001-C.zh-Hans.srt",
		},
		{
			name:             "skip_true_skips_search_for_hardcoded_C",
			srcFile:          "SSIS-001-C.mp4",
			skipHardcodedSub: true,
			wantSearchHits:   0,
			wantDownloadHits: 0,
			wantSubName:      "",
		},
		{
			name:             "skip_true_skips_search_for_hardcoded_UC",
			srcFile:          "SSIS-001-UC.mp4",
			skipHardcodedSub: true,
			wantSearchHits:   0,
			wantDownloadHits: 0,
			wantSubName:      "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			database := newTestDB(t)
			ms := newMockLinkCopyStorage(config.Backend115)
			javInbox := ms.ensurePath("/inbox/jav")
			ms.ensurePath("/library/jav")
			dir := ms.addDir(javInbox, strings.TrimSuffix(tc.srcFile, ".mp4"), settledMtime)
			ms.addFile(dir, tc.srcFile, 300<<20, settledMtime)

			src := &countingSubtitleSource{
				name:    "xunlei",
				results: []subtitle.Result{{Provider: "xunlei", ID: "zh1", Lang: "zh-Hans", Filename: "SSIS-001.zh-Hans.srt", Score: 90}},
				content: []byte("1\n00:00:01,000 --> 00:00:02,000\n中文字幕\n"),
				fname:   "SSIS-001.zh-Hans.srt",
			}
			subReg := subtitle.NewRegistry()
			subReg.Register(src)

			cfg := config.DefaultConfig()
			cfg.Backend = config.Backend115
			cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
			cfg.JavInbox = "/inbox/jav"
			cfg.JavLibrary = "/library/jav"
			cfg.Scraper.Enabled = true
			cfg.Translator.Enabled = false
			cfg.Artwork.Enabled = false
			cfg.Artwork.GenerateNFO = false
			cfg.Artwork.Mode = config.ArtworkModeCloud
			cfg.Subtitle = config.SubtitleConfig{
				Enabled:          true,
				MatchLocal:       true,
				OnlineEnabled:    true,
				OnlineProviders:  []string{"xunlei"},
				PreferredLangs:   []string{"zh-Hans", "zh"},
				AutoBackfill:     true,
				SkipHardcodedSub: tc.skipHardcodedSub,
			}
			cfg.Engine.DryRun = false
			cfg.Engine.MinVideoMB = 1
			cfg.Engine.SettleMinutes = 5
			if err := database.SaveConfig(ctx, cfg); err != nil {
				t.Fatal(err)
			}

			eng := New(database, NewHub(),
				WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
				WithScraperFactory(scraperFactory),
				WithSubtitleRegistry(subReg),
				WithNowFunc(func() time.Time { return now }),
				WithOpDelayOverride(0, 0),
			)

			rec, err := eng.RunOnce(ctx, nil, "manual")
			if err != nil || rec.JavCount != 1 {
				t.Fatalf("RunOnce = (%+v, %v)", rec, err)
			}
			if src.searchHits.Load() != tc.wantSearchHits {
				t.Fatalf("searchHits = %d, want %d", src.searchHits.Load(), tc.wantSearchHits)
			}
			if src.downloadHits.Load() != tc.wantDownloadHits {
				t.Fatalf("downloadHits = %d, want %d", src.downloadHits.Load(), tc.wantDownloadHits)
			}

			targetFiles := testNames(ms.listChildrenByPath("/library/jav/三上悠亚/SSIS-001 日本語タイトル"))
			if tc.wantSubName == "" {
				for _, f := range targetFiles {
					if strings.HasSuffix(strings.ToLower(f), ".srt") {
						t.Fatalf("expected no external subtitle when SkipHardcodedSub=true, got %v", targetFiles)
					}
				}
			} else if !slices.Contains(targetFiles, tc.wantSubName) {
				t.Fatalf("expected %q in target files %v", tc.wantSubName, targetFiles)
			}

			jobs, err := eng.ListScrapeJobs(ctx, "done", 10)
			if err != nil || len(jobs) != 1 {
				t.Fatalf("expected 1 done scrape job, got %+v (err=%v)", jobs, err)
			}
		})
	}
}

func TestSubtitleIngestForeignSubRequiresAutoTranslate(t *testing.T) {
	now := time.Unix(1736000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)
	jaSRT := []byte("1\n00:00:01,000 --> 00:00:02,000\nこんにちは世界\n")

	t.Run("auto_translate_false_skips_japanese_sub", func(t *testing.T) {
		ctx := context.Background()
		database := newTestDB(t)
		ms := newMockLinkCopyStorage(config.Backend115)
		javInbox := ms.ensurePath("/inbox/jav")
		ms.ensurePath("/library/jav")
		dir := ms.addDir(javInbox, "SSIS-001", settledMtime)
		ms.addFile(dir, "SSIS-001.mp4", 300<<20, settledMtime)

		src := &countingSubtitleSource{
			name:    "xunlei",
			results: []subtitle.Result{{Provider: "xunlei", ID: "ja1", Lang: "ja", Filename: "SSIS-001.ja.srt", Score: 95}},
			content: jaSRT,
			fname:   "SSIS-001.ja.srt",
		}
		subReg := subtitle.NewRegistry()
		subReg.Register(src)

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		cfg.JavInbox = "/inbox/jav"
		cfg.JavLibrary = "/library/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Artwork.Mode = config.ArtworkModeCloud
		cfg.Subtitle = config.SubtitleConfig{
			Enabled:         true,
			OnlineEnabled:   true,
			OnlineProviders: []string{"xunlei"},
			PreferredLangs:  []string{"zh-Hans", "zh"},
			AutoBackfill:    true,
			AutoTranslate:   false,
		}
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithSubtitleRegistry(subReg),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.JavCount != 1 {
			t.Fatalf("RunOnce = (%+v, %v)", rec, err)
		}
		if src.searchHits.Load() != 1 || src.downloadHits.Load() != 0 {
			t.Fatalf("expected searchHits=1 downloadHits=0, got search=%d download=%d", src.searchHits.Load(), src.downloadHits.Load())
		}
		targetFiles := testNames(ms.listChildrenByPath("/library/jav/三上悠亚/SSIS-001 日本語タイトル"))
		for _, f := range targetFiles {
			if strings.HasSuffix(strings.ToLower(f), ".srt") {
				t.Fatalf("foreign subtitle must not be downloaded when AutoTranslate=false, got %v", targetFiles)
			}
		}
		items, _, err := database.QueryMediaItems(ctx, db.MediaFilter{PageSize: 10})
		if err != nil || len(items) != 1 || items[0].HasSubtitle {
			t.Fatalf("expected HasSubtitle=false, got %+v (err=%v)", items, err)
		}
	})

	t.Run("auto_translate_true_without_translator_skips_japanese_sub", func(t *testing.T) {
		ctx := context.Background()
		database := newTestDB(t)
		ms := newMockLinkCopyStorage(config.Backend115)
		javInbox := ms.ensurePath("/inbox/jav")
		ms.ensurePath("/library/jav")
		dir := ms.addDir(javInbox, "SSIS-001", settledMtime)
		ms.addFile(dir, "SSIS-001.mp4", 300<<20, settledMtime)

		src := &countingSubtitleSource{
			name:    "xunlei",
			results: []subtitle.Result{{Provider: "xunlei", ID: "ja1", Lang: "ja", Filename: "SSIS-001.ja.srt", Score: 95}},
			content: jaSRT,
			fname:   "SSIS-001.ja.srt",
		}
		subReg := subtitle.NewRegistry()
		subReg.Register(src)

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		cfg.JavInbox = "/inbox/jav"
		cfg.JavLibrary = "/library/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Artwork.Mode = config.ArtworkModeCloud
		cfg.Subtitle = config.SubtitleConfig{
			Enabled:         true,
			OnlineEnabled:   true,
			OnlineProviders: []string{"xunlei"},
			PreferredLangs:  []string{"zh-Hans", "zh"},
			AutoBackfill:    true,
			AutoTranslate:   true,
		}
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithSubtitleRegistry(subReg),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.JavCount != 1 {
			t.Fatalf("RunOnce = (%+v, %v)", rec, err)
		}
		if src.downloadHits.Load() != 0 {
			t.Fatalf("expected foreign subtitle skipped when Translator.Enabled=false, got downloadHits=%d", src.downloadHits.Load())
		}
	})

	t.Run("auto_translate_true_with_translator_translates_and_sets_has_subtitle", func(t *testing.T) {
		ctx := context.Background()
		trSrv := newMockSubtitleDeepLXServer(t, 0)
		database := newTestDB(t)
		ms := newMockLinkCopyStorage(config.Backend115)
		javInbox := ms.ensurePath("/inbox/jav")
		ms.ensurePath("/library/jav")
		dir := ms.addDir(javInbox, "SSIS-001", settledMtime)
		ms.addFile(dir, "SSIS-001.mp4", 300<<20, settledMtime)

		src := &countingSubtitleSource{
			name:    "xunlei",
			results: []subtitle.Result{{Provider: "xunlei", ID: "ja1", Lang: "ja", Filename: "SSIS-001.ja.srt", Score: 95}},
			content: jaSRT,
			fname:   "SSIS-001.ja.srt",
		}
		subReg := subtitle.NewRegistry()
		subReg.Register(src)

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		cfg.JavInbox = "/inbox/jav"
		cfg.JavLibrary = "/library/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator = config.TranslatorConfig{
			Enabled:        true,
			Provider:       config.TranslatorDeepLX,
			BaseURL:        trSrv.URL,
			TargetLang:     "zh-CN",
			TranslateTitle: false,
			TimeoutSec:     5,
		}
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Artwork.Mode = config.ArtworkModeCloud
		cfg.Subtitle = config.SubtitleConfig{
			Enabled:         true,
			OnlineEnabled:   true,
			OnlineProviders: []string{"xunlei"},
			PreferredLangs:  []string{"zh-Hans", "zh"},
			AutoBackfill:    true,
			AutoTranslate:   true,
			TranslateMode:   "zh-Hans",
		}
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithSubtitleRegistry(subReg),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.JavCount != 1 {
			t.Fatalf("RunOnce = (%+v, %v)", rec, err)
		}
		if src.searchHits.Load() != 1 || src.downloadHits.Load() != 1 {
			t.Fatalf("expected searchHits=1 downloadHits=1, got search=%d download=%d", src.searchHits.Load(), src.downloadHits.Load())
		}

		children := ms.listChildrenByPath("/library/jav/三上悠亚/SSIS-001 日本語タイトル")
		subID := ""
		for _, ch := range children {
			if ch.name == "SSIS-001.zh-Hans.srt" {
				subID = ch.id
				break
			}
		}
		if subID == "" {
			t.Fatalf("expected translated SSIS-001.zh-Hans.srt in %v", testNames(children))
		}
		ms.mu.Lock()
		gotSub := string(ms.blobs[subID])
		ms.mu.Unlock()
		if !strings.Contains(gotSub, "你好世界") {
			t.Fatalf("expected translated Chinese subtitle content, got:\n%s", gotSub)
		}

		items, _, err := database.QueryMediaItems(ctx, db.MediaFilter{PageSize: 10})
		if err != nil || len(items) != 1 || !items[0].HasSubtitle {
			t.Fatalf("expected HasSubtitle=true after auto-translation, got %+v (err=%v)", items, err)
		}
	})

	t.Run("auto_translate_failure_does_not_mark_has_subtitle", func(t *testing.T) {
		ctx := context.Background()
		trSrv := newMockSubtitleDeepLXServer(t, http.StatusInternalServerError)
		database := newTestDB(t)
		ms := newMockLinkCopyStorage(config.Backend115)
		javInbox := ms.ensurePath("/inbox/jav")
		ms.ensurePath("/library/jav")
		dir := ms.addDir(javInbox, "SSIS-001", settledMtime)
		ms.addFile(dir, "SSIS-001.mp4", 300<<20, settledMtime)

		src := &countingSubtitleSource{
			name:    "xunlei",
			results: []subtitle.Result{{Provider: "xunlei", ID: "ja1", Lang: "ja", Filename: "SSIS-001.ja.srt", Score: 95}},
			content: jaSRT,
			fname:   "SSIS-001.ja.srt",
		}
		subReg := subtitle.NewRegistry()
		subReg.Register(src)

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		cfg.JavInbox = "/inbox/jav"
		cfg.JavLibrary = "/library/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator = config.TranslatorConfig{
			Enabled:        true,
			Provider:       config.TranslatorDeepLX,
			BaseURL:        trSrv.URL,
			TargetLang:     "zh-CN",
			TranslateTitle: false,
			TimeoutSec:     5,
		}
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Artwork.Mode = config.ArtworkModeCloud
		cfg.Subtitle = config.SubtitleConfig{
			Enabled:         true,
			OnlineEnabled:   true,
			OnlineProviders: []string{"xunlei"},
			PreferredLangs:  []string{"zh-Hans", "zh"},
			AutoBackfill:    true,
			AutoTranslate:   true,
			TranslateMode:   "zh-Hans",
		}
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithSubtitleRegistry(subReg),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.JavCount != 1 {
			t.Fatalf("RunOnce = (%+v, %v)", rec, err)
		}
		items, _, err := database.QueryMediaItems(ctx, db.MediaFilter{PageSize: 10})
		if err != nil || len(items) != 1 || items[0].HasSubtitle {
			t.Fatalf("translation failure must keep HasSubtitle=false, got %+v (err=%v)", items, err)
		}
	})

	t.Run("empty_cand_lang_falls_back_to_filename_chinese_detection", func(t *testing.T) {
		ctx := context.Background()
		database := newTestDB(t)
		ms := newMockLinkCopyStorage(config.Backend115)
		javInbox := ms.ensurePath("/inbox/jav")
		ms.ensurePath("/library/jav")
		dir := ms.addDir(javInbox, "SSIS-001", settledMtime)
		ms.addFile(dir, "SSIS-001.mp4", 300<<20, settledMtime)

		src := &countingSubtitleSource{
			name: "xunlei",
			results: []subtitle.Result{
				{Provider: "xunlei", ID: "ja1", Lang: "ja", Filename: "SSIS-001.ja.srt", Score: 100},
				{Provider: "xunlei", ID: "zh1", Lang: "", Filename: "SSIS-001.zh.srt", Score: 80},
			},
			content: []byte("1\n00:00:01,000 --> 00:00:02,000\n文件名中文\n"),
			fname:   "SSIS-001.srt",
		}
		subReg := subtitle.NewRegistry()
		subReg.Register(src)

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		cfg.JavInbox = "/inbox/jav"
		cfg.JavLibrary = "/library/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Artwork.Mode = config.ArtworkModeCloud
		cfg.Subtitle = config.SubtitleConfig{
			Enabled:         true,
			OnlineEnabled:   true,
			OnlineProviders: []string{"xunlei"},
			PreferredLangs:  []string{"zh-Hans", "zh"},
			AutoBackfill:    true,
			AutoTranslate:   false,
		}
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithSubtitleRegistry(subReg),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.JavCount != 1 {
			t.Fatalf("RunOnce = (%+v, %v)", rec, err)
		}
		targetFiles := testNames(ms.listChildrenByPath("/library/jav/三上悠亚/SSIS-001 日本語タイトル"))
		if !slices.Contains(targetFiles, "SSIS-001.zh.srt") {
			t.Fatalf("expected SSIS-001.zh.srt via filename lang fallback, got %v", targetFiles)
		}
		items, _, err := database.QueryMediaItems(ctx, db.MediaFilter{PageSize: 10})
		if err != nil || len(items) != 1 || !items[0].HasSubtitle {
			t.Fatalf("expected HasSubtitle=true, got %+v (err=%v)", items, err)
		}
	})
}

func TestSubtitleIngestCloudModeMirrorsToLocalStrm(t *testing.T) {
	now := time.Unix(1736000000, 0)
	settledMtime := now.Add(-30 * time.Minute).Unix()
	scraperFactory, _ := newMockScraperFactory(t, nil, nil)
	subContent := []byte("1\n00:00:01,000 --> 00:00:02,000\n云端同步中文字幕\n")

	t.Run("cloud_mode_mirrors_online_subtitle_to_local_strm", func(t *testing.T) {
		ctx := context.Background()
		database := newTestDB(t)
		ms := newMockLinkCopyStorage(config.Backend115)
		javInbox := ms.ensurePath("/inbox/jav")
		ms.ensurePath("/library/jav")
		dir := ms.addDir(javInbox, "SSIS-001", settledMtime)
		ms.addFileWithPickCode(dir, "SSIS-001.mp4", 300<<20, settledMtime, "pc_ssis001")

		strmRoot := filepath.Join(t.TempDir(), "strm")

		src := &countingSubtitleSource{
			name:    "xunlei",
			results: []subtitle.Result{{Provider: "xunlei", ID: "zh1", Lang: "zh-Hans", Filename: "SSIS-001.zh-Hans.srt", Score: 95}},
			content: subContent,
			fname:   "SSIS-001.zh-Hans.srt",
		}
		subReg := subtitle.NewRegistry()
		subReg.Register(src)

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		cfg.JavInbox = "/inbox/jav"
		cfg.JavLibrary = "/library/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Artwork.Mode = config.ArtworkModeCloud
		cfg.Artwork.OverwritePolicy = config.OverwriteFillMissing
		cfg.Strm = config.DefaultStrmConfig()
		cfg.Strm.Enabled = true
		cfg.Strm.OutputRoot = strmRoot
		cfg.Strm.PlaybackBaseURL = "http://127.0.0.1:8686"
		cfg.Strm.SignSecret = "test-secret-0123456789abcdef"
		cfg.Strm.SyncOnIngest = true
		cfg.Strm.SyncSubtitles = true
		cfg.Subtitle = config.SubtitleConfig{
			Enabled:         true,
			OnlineEnabled:   true,
			OnlineProviders: []string{"xunlei"},
			PreferredLangs:  []string{"zh-Hans", "zh"},
			AutoBackfill:    true,
		}
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithSubtitleRegistry(subReg),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.JavCount != 1 {
			t.Fatalf("RunOnce = (%+v, %v)", rec, err)
		}

		// 1. Cloud directory has subtitle.
		cloudDir := "/library/jav/三上悠亚/SSIS-001 日本語タイトル"
		cloudChildren := ms.listChildrenByPath(cloudDir)
		cloudSubID := ""
		for _, ch := range cloudChildren {
			if ch.name == "SSIS-001.zh-Hans.srt" {
				cloudSubID = ch.id
				break
			}
		}
		if cloudSubID == "" {
			t.Fatalf("expected SSIS-001.zh-Hans.srt in cloud dir %s, got %v", cloudDir, testNames(cloudChildren))
		}
		ms.mu.Lock()
		cloudSubBytes := ms.blobs[cloudSubID]
		ms.mu.Unlock()
		if string(cloudSubBytes) != string(subContent) {
			t.Fatalf("cloud subtitle bytes mismatch: got %q", string(cloudSubBytes))
		}

		// 2. Local STRM directory ALSO has mirrored subtitle right beside SSIS-001.strm.
		strmRelDir := resolveEngineLocalStrmRelDir(cfg, "jav", cloudDir, "三上悠亚/SSIS-001 日本語タイトル")
		localStrmSubPath := filepath.Join(strmRoot, filepath.FromSlash(strmRelDir), "SSIS-001.zh-Hans.srt")
		gotLocalBytes, err := os.ReadFile(localStrmSubPath)
		if err != nil {
			t.Fatalf("expected mirrored subtitle at local STRM path %s: %v", localStrmSubPath, err)
		}
		if string(gotLocalBytes) != string(subContent) {
			t.Fatalf("local STRM subtitle bytes mismatch: got %q, want %q", string(gotLocalBytes), string(subContent))
		}
		localStrmVideoPath := filepath.Join(strmRoot, filepath.FromSlash(strmRelDir), "SSIS-001.strm")
		if _, err := os.Stat(localStrmVideoPath); err != nil {
			t.Fatalf("expected .strm file beside mirrored subtitle at %s: %v", localStrmVideoPath, err)
		}

		// 3. Catalog records stay clean (cloud identity preserved + HasSubtitle=true + job done).
		items, _, err := database.QueryMediaItems(ctx, db.MediaFilter{PageSize: 10})
		if err != nil || len(items) != 1 || !items[0].HasSubtitle {
			t.Fatalf("expected HasSubtitle=true, got %+v (err=%v)", items, err)
		}
		assets, err := database.ListMediaAssets(ctx, items[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		foundSubAsset := false
		for _, a := range assets {
			if a.Kind == "subtitle" && a.Status == "present" && a.CloudFileID != "" {
				foundSubAsset = true
			}
		}
		if !foundSubAsset {
			t.Fatalf("expected clean present cloud subtitle asset, got %+v", assets)
		}
		jobs, err := eng.ListScrapeJobs(ctx, "done", 10)
		if err != nil || len(jobs) != 1 {
			t.Fatalf("expected 1 done scrape job, got %+v (err=%v)", jobs, err)
		}
	})

	t.Run("cloud_mode_respects_fill_missing_and_sync_subtitles_false", func(t *testing.T) {
		ctx := context.Background()
		database := newTestDB(t)
		ms := newMockLinkCopyStorage(config.Backend115)
		javInbox := ms.ensurePath("/inbox/jav")
		ms.ensurePath("/library/jav")
		dir := ms.addDir(javInbox, "SSIS-001", settledMtime)
		ms.addFileWithPickCode(dir, "SSIS-001.mp4", 300<<20, settledMtime, "pc_ssis001")

		strmRoot := filepath.Join(t.TempDir(), "strm")

		src := &countingSubtitleSource{
			name:    "xunlei",
			results: []subtitle.Result{{Provider: "xunlei", ID: "zh1", Lang: "zh-Hans", Filename: "SSIS-001.zh-Hans.srt", Score: 95}},
			content: subContent,
			fname:   "SSIS-001.zh-Hans.srt",
		}
		subReg := subtitle.NewRegistry()
		subReg.Register(src)

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		cfg.JavInbox = "/inbox/jav"
		cfg.JavLibrary = "/library/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Artwork.Mode = config.ArtworkModeCloud
		cfg.Artwork.OverwritePolicy = config.OverwriteFillMissing
		cfg.Strm = config.DefaultStrmConfig()
		cfg.Strm.Enabled = true
		cfg.Strm.OutputRoot = strmRoot
		cfg.Strm.PlaybackBaseURL = "http://127.0.0.1:8686"
		cfg.Strm.SignSecret = "test-secret-0123456789abcdef"
		cfg.Strm.SyncOnIngest = true
		cfg.Strm.SyncSubtitles = true
		cfg.Subtitle = config.SubtitleConfig{
			Enabled:         true,
			OnlineEnabled:   true,
			OnlineProviders: []string{"xunlei"},
			PreferredLangs:  []string{"zh-Hans", "zh"},
			AutoBackfill:    true,
		}
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		// Pre-populate an existing local STRM subtitle; fill_missing must keep it intact.
		cloudDir := "/library/jav/三上悠亚/SSIS-001 日本語タイトル"
		strmRelDir := resolveEngineLocalStrmRelDir(cfg, "jav", cloudDir, "三上悠亚/SSIS-001 日本語タイトル")
		existingSubPath := filepath.Join(strmRoot, filepath.FromSlash(strmRelDir), "SSIS-001.zh-Hans.srt")
		if err := os.MkdirAll(filepath.Dir(existingSubPath), 0o755); err != nil {
			t.Fatal(err)
		}
		existingContent := []byte("EXISTING-LOCAL-SUB")
		if err := os.WriteFile(existingSubPath, existingContent, 0o644); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithSubtitleRegistry(subReg),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.JavCount != 1 {
			t.Fatalf("RunOnce = (%+v, %v)", rec, err)
		}
		gotLocal, err := os.ReadFile(existingSubPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotLocal) != string(existingContent) {
			t.Fatalf("fill_missing should keep existing local STRM subtitle, got %q", string(gotLocal))
		}
	})

	t.Run("cloud_mode_with_sync_subtitles_disabled_does_not_mirror", func(t *testing.T) {
		ctx := context.Background()
		database := newTestDB(t)
		ms := newMockLinkCopyStorage(config.Backend115)
		javInbox := ms.ensurePath("/inbox/jav")
		ms.ensurePath("/library/jav")
		dir := ms.addDir(javInbox, "SSIS-001", settledMtime)
		ms.addFileWithPickCode(dir, "SSIS-001.mp4", 300<<20, settledMtime, "pc_ssis001")

		strmRoot := filepath.Join(t.TempDir(), "strm")

		src := &countingSubtitleSource{
			name:    "xunlei",
			results: []subtitle.Result{{Provider: "xunlei", ID: "zh1", Lang: "zh-Hans", Filename: "SSIS-001.zh-Hans.srt", Score: 95}},
			content: subContent,
			fname:   "SSIS-001.zh-Hans.srt",
		}
		subReg := subtitle.NewRegistry()
		subReg.Register(src)

		cfg := config.DefaultConfig()
		cfg.Backend = config.Backend115
		cfg.Cookies115 = "UID=1_A1_1; CID=2; SEID=3"
		cfg.JavInbox = "/inbox/jav"
		cfg.JavLibrary = "/library/jav"
		cfg.Scraper.Enabled = true
		cfg.Translator.Enabled = false
		cfg.Artwork.Enabled = false
		cfg.Artwork.GenerateNFO = false
		cfg.Artwork.Mode = config.ArtworkModeCloud
		cfg.Strm = config.DefaultStrmConfig()
		cfg.Strm.Enabled = true
		cfg.Strm.OutputRoot = strmRoot
		cfg.Strm.PlaybackBaseURL = "http://127.0.0.1:8686"
		cfg.Strm.SignSecret = "test-secret-0123456789abcdef"
		cfg.Strm.SyncOnIngest = true
		cfg.Strm.SyncSubtitles = false
		cfg.Subtitle = config.SubtitleConfig{
			Enabled:         true,
			OnlineEnabled:   true,
			OnlineProviders: []string{"xunlei"},
			PreferredLangs:  []string{"zh-Hans", "zh"},
			AutoBackfill:    true,
		}
		cfg.Engine.DryRun = false
		cfg.Engine.MinVideoMB = 1
		cfg.Engine.SettleMinutes = 5
		if err := database.SaveConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		eng := New(database, NewHub(),
			WithStorageFactory(func(config.AppConfig) (storage.Client, error) { return ms, nil }),
			WithScraperFactory(scraperFactory),
			WithSubtitleRegistry(subReg),
			WithNowFunc(func() time.Time { return now }),
			WithOpDelayOverride(0, 0),
		)

		rec, err := eng.RunOnce(ctx, nil, "manual")
		if err != nil || rec.JavCount != 1 {
			t.Fatalf("RunOnce = (%+v, %v)", rec, err)
		}
		cloudDir := "/library/jav/三上悠亚/SSIS-001 日本語タイトル"
		if !slices.Contains(testNames(ms.listChildrenByPath(cloudDir)), "SSIS-001.zh-Hans.srt") {
			t.Fatalf("expected cloud subtitle delivered")
		}
		strmRelDir := resolveEngineLocalStrmRelDir(cfg, "jav", cloudDir, "三上悠亚/SSIS-001 日本語タイトル")
		localStrmSubPath := filepath.Join(strmRoot, filepath.FromSlash(strmRelDir), "SSIS-001.zh-Hans.srt")
		if _, err := os.Stat(localStrmSubPath); !os.IsNotExist(err) {
			t.Fatalf("expected no local STRM subtitle when SyncSubtitles=false, stat err=%v", err)
		}
	})
}
