package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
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
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/library"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

type stubSubtitleCenterProvider struct {
	name string
}

func (p stubSubtitleCenterProvider) Name() string { return p.name }

func (p stubSubtitleCenterProvider) Search(_ context.Context, q subtitle.Query) ([]subtitle.Result, error) {
	num := strings.ToUpper(strings.TrimSpace(q.Number))
	switch {
	case strings.Contains(num, "SSIS-001") || strings.Contains(num, "SSIS001"):
		return []subtitle.Result{
			{
				Provider:    p.name,
				ID:          "ssis-zh-zip",
				Title:       "SSIS-001 中文精校字幕包",
				Lang:        "zh-Hans",
				Filename:    "SSIS-001.zip",
				DownloadURL: "https://sub.test/ssis-zh.zip",
				Score:       135,
				Downloads:   220,
				Format:      "zip",
			},
			{
				Provider:    p.name,
				ID:          "ssis-ja",
				Title:       "SSIS-001 日本語字幕",
				Lang:        "ja",
				Filename:    "SSIS-001.ja.srt",
				DownloadURL: "https://sub.test/ssis-ja.srt",
				Score:       110,
				Downloads:   80,
				Format:      "srt",
			},
		}, nil
	case strings.Contains(num, "ABP-200") || strings.Contains(num, "ABP200"):
		return []subtitle.Result{
			{
				Provider:    p.name,
				ID:          "abp-ja",
				Title:       "ABP-200 日本語字幕",
				Lang:        "ja",
				Filename:    "ABP-200.ja.srt",
				DownloadURL: "https://sub.test/abp-ja.srt",
				Score:       115,
				Downloads:   42,
				Format:      "srt",
			},
		}, nil
	default:
		return []subtitle.Result{}, nil
	}
}

func (p stubSubtitleCenterProvider) Download(_ context.Context, r subtitle.Result) ([]byte, string, error) {
	switch r.ID {
	case "ssis-zh-zip":
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		fw, err := zw.Create("SSIS-001.chs.srt")
		if err != nil {
			return nil, "", err
		}
		_, _ = fw.Write([]byte("1\n00:00:01,000 --> 00:00:03,000\n压缩包内简体中文字幕第一行\n\n2\n00:00:04,000 --> 00:00:06,000\n压缩包内简体中文字幕第二行\n"))
		_ = zw.Close()
		return buf.Bytes(), "SSIS-001.zip", nil
	case "ssis-ja":
		return []byte("1\n00:00:01,000 --> 00:00:03,000\nこんにちは世界\n\n2\n00:00:04,000 --> 00:00:06,000\nありがとう\n"), "SSIS-001.ja.srt", nil
	case "abp-ja":
		return []byte("1\n00:00:02,000 --> 00:00:05,000\nおはようございます\n"), "ABP-200.ja.srt", nil
	default:
		return nil, "", fmt.Errorf("unknown subtitle id %q", r.ID)
	}
}

func startMockSubtitleTranslatorServer(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		userMsg := ""
		for _, m := range req.Messages {
			if m.Role == "user" {
				userMsg = m.Content
			}
		}
		repl := strings.NewReplacer(
			"こんにちは世界", "你好世界",
			"ありがとう", "非常感谢",
			"おはようございます", "早上好",
		)
		translated := repl.Replace(userMsg)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": translated}},
			},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSubtitleCenterEndpointsEndToEnd(t *testing.T) {
	localRoot := t.TempDir()
	strmRoot := t.TempDir()
	localSubDir := t.TempDir()

	for _, num := range []string{"SSIS-001", "ABP-200", "NONE-999"} {
		dir := filepath.Join(localRoot, num)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, num+".mp4"), []byte("video-payload-123456"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var translateHits atomic.Int32
	trSrv := startMockSubtitleTranslatorServer(t, &translateHits)

	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	subRegFactory := func(config.AppConfig) *subtitle.Registry {
		reg := subtitle.NewRegistry()
		reg.Register(stubSubtitleCenterProvider{name: "mocksub"})
		return reg
	}

	eng := engine.New(database, engine.NewHub(), engine.WithOpDelayOverride(0, 0))
	libSvc := library.New(database, eng.CoverService(), storage.NewClientFromConfig, library.Options{
		DataDir:          dataDir,
		SubtitleRegistry: subRegFactory,
	})
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithLibraryService(libSvc))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	env := &testEnv{
		db:     database,
		srv:    srv,
		httpTS: ts,
		client: &http.Client{Jar: jar, Timeout: 10 * time.Second},
	}
	env.login(t, "secret")

	// Configure local storage, STRM output root, translator, and subtitle sources.
	configureStorage(t, env, map[string]any{
		"backend":    "local",
		"local_root": localRoot,
		"engine": map[string]any{
			"op_delay_min_sec": 0,
			"op_delay_max_sec": 0,
		},
		"strm": map[string]any{
			"enabled":     true,
			"output_root": strmRoot,
		},
		"translator": map[string]any{
			"enabled":  true,
			"provider": "openai",
			"base_url": trSrv.URL,
			"api_key":  "sk-sub-test",
			"model":    "gpt-4o-mini",
		},
		"subtitle": map[string]any{
			"enabled":         true,
			"online_enabled":  true,
			"xunlei_base_url": "https://xunlei.mirror.example",
			"github_repos":    []string{"owner/subs@main"},
			"local_dirs":      []string{localSubDir},
			"auto_translate":  true,
			"translate_mode":  "zh-Hans",
			"custom_sources": []map[string]any{
				{
					"id":           "my-custom",
					"name":         "自定义源A",
					"enabled":      true,
					"url_template": "https://custom.example/search?q={number}",
				},
			},
		},
	})

	// Add & scan library root so SSIS-001, ABP-200, NONE-999 are indexed.
	resp, raw := env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
		"name":        "Local Sub Test",
		"category_id": "jav",
		"backend":     "local",
		"root_kind":   "library",
		"root_path":   localRoot,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create root status=%d body=%s", resp.StatusCode, raw)
	}
	var root db.LibraryRoot
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatalf("unmarshal root: %v", err)
	}
	if resp, raw := env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/roots/%d/scan", root.ID), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("scan root status=%d body=%s", resp.StatusCode, raw)
	}

	items, _, err := libSvc.ListItems(context.Background(), db.MediaFilter{RootID: root.ID, Page: 1, PageSize: 20})
	if err != nil || len(items) != 3 {
		t.Fatalf("ListItems len=%d err=%v", len(items), err)
	}
	itemByNum := map[string]int64{}
	for _, it := range items {
		itemByNum[strings.ToUpper(it.Number)] = it.ID
	}
	ssisID := itemByNum["SSIS-001"]
	abpID := itemByNum["ABP-200"]
	noneID := itemByNum["NONE-999"]
	if ssisID == 0 || abpID == 0 || noneID == 0 {
		t.Fatalf("missing scanned item IDs: %+v", itemByNum)
	}

	// 1. GET /api/subtitles/providers
	resp, raw = env.doJSON(t, http.MethodGet, "/api/subtitles/providers", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/subtitles/providers status=%d body=%s", resp.StatusCode, raw)
	}
	var provResp library.SubtitleProvidersResponse
	if err := json.Unmarshal(raw, &provResp); err != nil {
		t.Fatalf("unmarshal providers: %v", err)
	}
	if !provResp.OnlineEnabled || !provResp.TranslatorEnabled || provResp.TranslatorProvider != "openai" || !provResp.AutoTranslate || provResp.TranslateMode != "zh-Hans" {
		t.Fatalf("unexpected providers header state: %+v", provResp)
	}
	if len(provResp.Providers) != 5 {
		t.Fatalf("expected 4 builtin + 1 custom providers, got %d: %+v", len(provResp.Providers), provResp.Providers)
	}
	provByID := map[string]library.SubtitleProviderInfo{}
	for _, p := range provResp.Providers {
		provByID[p.ID] = p
	}
	if !provByID["subtitlecat"].Configured || !provByID["xunlei"].Configured || provByID["xunlei"].Category != "jp_primary" || !provByID["github"].Configured || !provByID["local_dir"].Configured || !provByID["my-custom"].Enabled || provByID["my-custom"].Category != "custom" {
		t.Fatalf("unexpected provider status map: %+v", provByID)
	}

	// 2. POST /api/subtitles/search (matched_media + number_variants + queried_providers)
	resp, raw = env.doJSON(t, http.MethodPost, "/api/subtitles/search", map[string]any{
		"number":    "SSIS-001-C",
		"providers": []string{"mocksub"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/subtitles/search status=%d body=%s", resp.StatusCode, raw)
	}
	var searchResp library.SubtitleStandaloneSearchResponse
	if err := json.Unmarshal(raw, &searchResp); err != nil {
		t.Fatalf("unmarshal search resp: %v", err)
	}
	if len(searchResp.Items) != 2 {
		t.Fatalf("expected 2 subtitle results, got %d: %+v", len(searchResp.Items), searchResp.Items)
	}
	if !slices.Equal(searchResp.QueriedProviders, []string{"mocksub"}) {
		t.Fatalf("unexpected queried_providers: %v", searchResp.QueriedProviders)
	}
	if !slices.Contains(searchResp.NumberVariants, "SSIS-001") || !slices.Contains(searchResp.NumberVariants, "SSIS001") {
		t.Fatalf("unexpected number_variants: %v", searchResp.NumberVariants)
	}
	if len(searchResp.MatchedMedia) != 1 || searchResp.MatchedMedia[0].ID != ssisID || searchResp.MatchedMedia[0].Number != "SSIS-001" {
		t.Fatalf("unexpected matched_media: %+v", searchResp.MatchedMedia)
	}

	// Empty search query returns 400.
	if badResp, _ := env.doJSON(t, http.MethodPost, "/api/subtitles/search", map[string]any{}); badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty standalone search status=%d, want 400", badResp.StatusCode)
	}

	// 3. POST /api/subtitles/preview (including ZIP archive auto-extraction)
	resp, raw = env.doJSON(t, http.MethodPost, "/api/subtitles/preview", map[string]any{
		"result":    searchResp.Items[0],
		"max_lines": 20,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/subtitles/preview status=%d body=%s", resp.StatusCode, raw)
	}
	var prevResp library.SubtitleOnlinePreview
	if err := json.Unmarshal(raw, &prevResp); err != nil {
		t.Fatalf("unmarshal preview: %v", err)
	}
	if prevResp.Filename != "SSIS-001.chs.srt" || prevResp.Format != "srt" || prevResp.Cues != 2 || prevResp.Size <= 0 || !strings.Contains(strings.Join(prevResp.Lines, "\n"), "压缩包内简体中文字幕第一行") {
		t.Fatalf("unexpected online preview: %+v", prevResp)
	}

	// 4. POST /api/subtitles/download-file (header injection defense + bilingual translation stream)
	dlReqBody, _ := json.Marshal(map[string]any{
		"result":             searchResp.Items[1], // ssis-ja
		"translate_mode":     "bilingual",
		"preferred_filename": "SSIS-001 中文\"\r\nX-Evil: 1.srt",
	})
	dlReq, _ := http.NewRequest(http.MethodPost, env.httpTS.URL+"/api/subtitles/download-file", bytes.NewReader(dlReqBody))
	dlReq.Header.Set("Content-Type", "application/json")
	dlReq.Header.Set("X-Requested-With", "KuraKeep")
	dlResp, err := env.client.Do(dlReq)
	if err != nil {
		t.Fatalf("download-file request err=%v", err)
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("download-file status=%d body=%s", dlResp.StatusCode, dlBytes)
	}
	if ct := dlResp.Header.Get("Content-Type"); !strings.Contains(ct, "text/plain") || !strings.Contains(ct, "utf-8") {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	if dlResp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing X-Content-Type-Options: nosniff")
	}
	cd := dlResp.Header.Get("Content-Disposition")
	if !strings.HasPrefix(cd, `attachment; filename="`) || !strings.Contains(cd, `filename*=UTF-8''`) || strings.ContainsAny(cd, "\r\n") {
		t.Fatalf("unexpected Content-Disposition: %q", cd)
	}
	xSubName := dlResp.Header.Get("X-Subtitle-Filename")
	decodedName, err := url.PathUnescape(xSubName)
	if err != nil || !strings.Contains(decodedName, "SSIS-001") || !strings.HasSuffix(decodedName, ".srt") || strings.ContainsAny(decodedName, "\r\n\"") {
		t.Fatalf("unexpected X-Subtitle-Filename: raw=%q decoded=%q err=%v", xSubName, decodedName, err)
	}
	dlText := string(dlBytes)
	if !strings.Contains(dlText, "你好世界") || !strings.Contains(dlText, "こんにちは世界") {
		t.Fatalf("expected bilingual translated content, got:\n%s", dlText)
	}

	// 5. POST /api/media/items/{id}/subtitles/download (translate_mode + STRM mirror sync)
	syncTrue := true
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/items/%d/subtitles/download", ssisID), map[string]any{
		"result":         searchResp.Items[1], // ssis-ja
		"translate_mode": "zh-Hans",
		"sync_strm":      syncTrue,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download media subtitle status=%d body=%s", resp.StatusCode, raw)
	}
	var dlView library.SubtitleFileView
	if err := json.Unmarshal(raw, &dlView); err != nil {
		t.Fatalf("unmarshal SubtitleFileView: %v", err)
	}
	if !dlView.Translated || !dlView.StrmSynced || dlView.Lang != "zh-Hans" || !strings.HasSuffix(dlView.FileName, ".zh-Hans.srt") {
		t.Fatalf("unexpected SubtitleFileView after translate+STRM sync: %+v", dlView)
	}
	localSubBytes, err := os.ReadFile(filepath.Join(localRoot, "SSIS-001", dlView.FileName))
	if err != nil || !strings.Contains(string(localSubBytes), "你好世界") {
		t.Fatalf("expected translated subtitle in target dir, err=%v content=%q", err, string(localSubBytes))
	}
	savedCfg, _ := env.db.LoadConfig(context.Background())
	strmSubPath := filepath.Join(strmRoot, strm.CategorySubdirName(savedCfg, "jav"), "SSIS-001", dlView.FileName)
	strmSubBytes, err := os.ReadFile(strmSubPath)
	if err != nil || !bytes.Equal(localSubBytes, strmSubBytes) {
		t.Fatalf("expected identical subtitle mirrored to STRM dir (%s), err=%v strm=%q", strmSubPath, err, string(strmSubBytes))
	}

	// 6. POST /api/subtitles/batch-match (1 direct Chinese + 1 auto-translated JA + 1 not_found)
	resp, raw = env.doJSON(t, http.MethodPost, "/api/subtitles/batch-match", map[string]any{
		"item_ids":         []int64{ssisID, abpID, noneID},
		"auto_translate":   true,
		"translate_mode":   "zh-Hans",
		"overwrite_policy": "overwrite",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch-match status=%d body=%s", resp.StatusCode, raw)
	}
	var batchResp library.SubtitleBatchMatchResponse
	if err := json.Unmarshal(raw, &batchResp); err != nil {
		t.Fatalf("unmarshal batchResp: %v", err)
	}
	if batchResp.Total != 3 || batchResp.Succeeded != 2 || batchResp.Skipped != 1 || batchResp.Failed != 0 || len(batchResp.Results) != 3 {
		t.Fatalf("unexpected batchResp summary: %+v", batchResp)
	}
	resByID := map[int64]library.SubtitleBatchMatchItemResult{}
	for _, r := range batchResp.Results {
		resByID[r.ItemID] = r
	}
	if resByID[ssisID].Status != "ok" || resByID[ssisID].Translated || !resByID[ssisID].StrmSynced {
		t.Fatalf("expected SSIS-001 matched direct Chinese without translation: %+v", resByID[ssisID])
	}
	if resByID[abpID].Status != "ok" || !resByID[abpID].Translated || resByID[abpID].Lang != "zh-Hans" || !resByID[abpID].StrmSynced {
		t.Fatalf("expected ABP-200 auto-translated from JA to zh-Hans: %+v", resByID[abpID])
	}
	if resByID[noneID].Status != "not_found" {
		t.Fatalf("expected NONE-999 not_found: %+v", resByID[noneID])
	}
	abpSubPath := filepath.Join(localRoot, "ABP-200", resByID[abpID].FileName)
	abpBytes, err := os.ReadFile(abpSubPath)
	if err != nil || !strings.Contains(string(abpBytes), "早上好") {
		t.Fatalf("expected translated ABP-200 subtitle on disk, err=%v content=%q", err, string(abpBytes))
	}

	// Batch limit (>30) rejected with 400.
	tooMany := make([]int64, 31)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	if limitResp, _ := env.doJSON(t, http.MethodPost, "/api/subtitles/batch-match", map[string]any{
		"item_ids": tooMany,
	}); limitResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("batch-match with 31 items status=%d, want 400", limitResp.StatusCode)
	}

	// Disabling translator blocks explicit translate_mode download with 400.
	configureStorage(t, env, map[string]any{
		"translator": map[string]any{"enabled": false},
	})
	if trDisabledResp, trDisabledRaw := env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/items/%d/subtitles/download", abpID), map[string]any{
		"result":         searchResp.Items[1],
		"translate_mode": "zh-Hans",
	}); trDisabledResp.StatusCode != http.StatusBadRequest || !strings.Contains(string(trDisabledRaw), "尚未启用翻译器") {
		t.Fatalf("expected 400 when translator disabled, got status=%d body=%s", trDisabledResp.StatusCode, trDisabledRaw)
	}
}

func TestBuildSubtitleRegistryGatesAndCaching(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Subtitle.Enabled = true
	cfg.Subtitle.OnlineEnabled = false
	cfg.Subtitle.XunleiBaseURL = "https://xunlei.example"
	cfg.Subtitle.GitHubRepos = []string{"owner/subs"}
	cfg.Subtitle.LocalDirs = []string{dir}
	cfg.Subtitle.CustomSources = []config.CustomSubtitleSource{{
		ID:          "my-src",
		Name:        "My Src",
		Enabled:     true,
		URLTemplate: "https://example.com/q={number}",
	}}

	// Bug fix verification: Enabled=true && OnlineEnabled=false must return empty registry when forceOnline=false!
	if names := library.DefaultSubtitleRegistry(cfg).Names(); len(names) != 0 {
		t.Fatalf("expected empty registry when OnlineEnabled=false, got %v", names)
	}
	cfg.Subtitle.Enabled = false
	cfg.Subtitle.OnlineEnabled = true
	if names := library.DefaultSubtitleRegistry(cfg).Names(); len(names) != 0 {
		t.Fatalf("expected empty registry when Enabled=false, got %v", names)
	}

	// forceOnline=true registers all configured built-in + custom sources.
	reg := library.BuildSubtitleRegistry(cfg, true)
	names := reg.Names()
	for _, want := range []string{"subtitlecat", "xunlei", "github", "local_dir", "my-src"} {
		if !slices.Contains(names, want) {
			t.Fatalf("BuildSubtitleRegistry(forceOnline=true) missing %q in %v", want, names)
		}
	}
	if len(names) != 5 {
		t.Fatalf("BuildSubtitleRegistry(forceOnline=true) expected 5 providers, got %v", names)
	}
}

func setupSubtitleBackfillEnv(t *testing.T, subRegFactory func(config.AppConfig) *subtitle.Registry, translatorEnabled bool) (*testEnv, *library.Service, string, string) {
	t.Helper()
	localRoot := t.TempDir()
	strmRoot := t.TempDir()

	var translateHits atomic.Int32
	trSrv := startMockSubtitleTranslatorServer(t, &translateHits)

	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	eng := engine.New(database, engine.NewHub(), engine.WithOpDelayOverride(0, 0))
	libSvc := library.New(database, eng.CoverService(), storage.NewClientFromConfig, library.Options{
		DataDir:          dataDir,
		SubtitleRegistry: subRegFactory,
	})
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithLibraryService(libSvc))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	env := &testEnv{
		db:     database,
		srv:    srv,
		httpTS: ts,
		client: &http.Client{Jar: jar, Timeout: 10 * time.Second},
	}
	env.login(t, "secret")

	configureStorage(t, env, map[string]any{
		"backend":    "local",
		"local_root": localRoot,
		"engine": map[string]any{
			"op_delay_min_sec": 0,
			"op_delay_max_sec": 0,
		},
		"strm": map[string]any{
			"enabled":     true,
			"output_root": strmRoot,
		},
		"translator": map[string]any{
			"enabled":  translatorEnabled,
			"provider": "openai",
			"base_url": trSrv.URL,
			"api_key":  "sk-sub-backfill-test",
			"model":    "gpt-4o-mini",
		},
		"subtitle": map[string]any{
			"enabled":        true,
			"online_enabled": true,
			"auto_translate": translatorEnabled,
			"translate_mode": "zh-Hans",
		},
	})
	return env, libSvc, localRoot, strmRoot
}

func seedLocalMediaRoot(t *testing.T, env *testEnv, name, categoryID, rootDir string) db.LibraryRoot {
	t.Helper()
	resp, raw := env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
		"name":        name,
		"category_id": categoryID,
		"backend":     "local",
		"root_kind":   "library",
		"root_path":   rootDir,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create root %q status=%d body=%s", name, resp.StatusCode, raw)
	}
	var root db.LibraryRoot
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatalf("unmarshal root: %v", err)
	}
	if resp, raw := env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/roots/%d/scan", root.ID), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("scan root %d status=%d body=%s", root.ID, resp.StatusCode, raw)
	}
	return root
}

func TestSubtitleBackfillAll_SuccessSyncStrmAndZeroMissing(t *testing.T) {
	subRegFactory := func(config.AppConfig) *subtitle.Registry {
		reg := subtitle.NewRegistry()
		reg.Register(stubSubtitleCenterProvider{name: "mocksub"})
		return reg
	}
	env, libSvc, localRoot, strmRoot := setupSubtitleBackfillEnv(t, subRegFactory, true)

	// Root 1 (jav): 3 missing (direct zh, ja->auto-translate, not_found) + 1 already has subtitle (must be excluded).
	javDir := filepath.Join(localRoot, "jav_lib")
	for _, num := range []string{"SSIS-001", "ABP-200", "NONE-999", "HAS-001"} {
		dir := filepath.Join(javDir, num)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, num+".mp4"), []byte("video-payload-123456"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(
		filepath.Join(javDir, "HAS-001", "HAS-001.zh-Hans.srt"),
		[]byte("1\n00:00:01,000 --> 00:00:02,000\n已有字幕\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	// Root 2 (uncensored): 1 missing item to verify sync_strm=false and 0-missing 200 response.
	uncDir := filepath.Join(localRoot, "unc_lib")
	if err := os.MkdirAll(filepath.Join(uncDir, "SSIS-001"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uncDir, "SSIS-001", "SSIS-001.mp4"), []byte("video-payload-123456"), 0o644); err != nil {
		t.Fatal(err)
	}

	rootJav := seedLocalMediaRoot(t, env, "JAV Root", "jav", javDir)
	rootUnc := seedLocalMediaRoot(t, env, "UNC Root", "uncensored", uncDir)

	itemsJav, _, err := libSvc.ListItems(context.Background(), db.MediaFilter{RootID: rootJav.ID, Page: 1, PageSize: 20})
	if err != nil || len(itemsJav) != 4 {
		t.Fatalf("ListItems(jav) len=%d err=%v", len(itemsJav), err)
	}
	for _, it := range itemsJav {
		if strings.EqualFold(it.Number, "HAS-001") && !it.HasSubtitle {
			t.Fatalf("expected HAS-001 scanned with HasSubtitle=true")
		}
	}

	// 1. Backfill category_id="jav" with auto_translate=true and sync_strm=true.
	syncTrue := true
	resp, raw := env.doJSON(t, http.MethodPost, "/api/subtitles/backfill-all/start", map[string]any{
		"category_id":    "jav",
		"auto_translate": true,
		"translate_mode": "zh-Hans",
		"sync_strm":      syncTrue,
		"interval_ms":    -1,
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /api/subtitles/backfill-all/start status=%d body=%s", resp.StatusCode, raw)
	}
	var startSnap engine.BgTaskSnapshot
	if err := json.Unmarshal(raw, &startSnap); err != nil {
		t.Fatalf("unmarshal startSnap: %v", err)
	}
	if startSnap.Kind != engine.BgKindSubtitleBackfill || startSnap.Total != 3 || !startSnap.Running {
		t.Fatalf("expected running subtitle_backfill with Total=3 (excluding HAS-001), got %+v", startSnap)
	}

	doneSnap := waitBgTaskDone(t, env, engine.BgKindSubtitleBackfill)
	if doneSnap.Status != engine.BgTaskDone || doneSnap.Total != 3 || doneSnap.Done != 3 {
		t.Fatalf("unexpected doneSnap lifecycle: %+v", doneSnap)
	}
	if doneSnap.Succeeded != 2 || doneSnap.Skipped != 0 || doneSnap.Failed != 0 {
		t.Fatalf("unexpected doneSnap counts: %+v", doneSnap)
	}
	if got := doneSnap.Meta["not_found"]; got != float64(1) {
		t.Fatalf("expected meta.not_found=1, got %#v (meta=%+v)", got, doneSnap.Meta)
	}
	if got := doneSnap.Meta["translated"]; got != float64(1) {
		t.Fatalf("expected meta.translated=1, got %#v (meta=%+v)", got, doneSnap.Meta)
	}
	if got := doneSnap.Meta["strm_synced"]; got != float64(2) {
		t.Fatalf("expected meta.strm_synced=2, got %#v (meta=%+v)", got, doneSnap.Meta)
	}

	// Verify local files + STRM mirror files for SSIS-001 (direct zh) and ABP-200 (translated ja->zh-Hans).
	savedCfg, _ := env.db.LoadConfig(context.Background())
	javStrmBase := filepath.Join(strmRoot, strm.CategorySubdirName(savedCfg, "jav"))

	ssisLocal := filepath.Join(javDir, "SSIS-001", "SSIS-001.zh-Hans.srt")
	ssisBytes, err := os.ReadFile(ssisLocal)
	if err != nil || !strings.Contains(string(ssisBytes), "压缩包内简体中文字幕第一行") {
		t.Fatalf("expected direct zh subtitle for SSIS-001, err=%v content=%q", err, string(ssisBytes))
	}
	ssisStrm := filepath.Join(javStrmBase, "SSIS-001", "SSIS-001.zh-Hans.srt")
	ssisStrmBytes, err := os.ReadFile(ssisStrm)
	if err != nil || !bytes.Equal(ssisBytes, ssisStrmBytes) {
		t.Fatalf("expected SSIS-001 subtitle mirrored to STRM (%s), err=%v", ssisStrm, err)
	}

	abpLocal := filepath.Join(javDir, "ABP-200", "ABP-200.zh-Hans.srt")
	abpBytes, err := os.ReadFile(abpLocal)
	if err != nil || !strings.Contains(string(abpBytes), "早上好") {
		t.Fatalf("expected translated subtitle for ABP-200, err=%v content=%q", err, string(abpBytes))
	}
	abpStrm := filepath.Join(javStrmBase, "ABP-200", "ABP-200.zh-Hans.srt")
	abpStrmBytes, err := os.ReadFile(abpStrm)
	if err != nil || !bytes.Equal(abpBytes, abpStrmBytes) {
		t.Fatalf("expected ABP-200 subtitle mirrored to STRM (%s), err=%v", abpStrm, err)
	}

	// 2. Backfill rootUnc with sync_strm=false -> local subtitle written, STRM not synced.
	syncFalse := false
	resp, raw = env.doJSON(t, http.MethodPost, "/api/subtitles/backfill-all/start", map[string]any{
		"root_id":     rootUnc.ID,
		"sync_strm":   syncFalse,
		"interval_ms": -1,
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("backfill rootUnc status=%d body=%s", resp.StatusCode, raw)
	}
	uncDone := waitBgTaskDone(t, env, engine.BgKindSubtitleBackfill)
	if uncDone.Status != engine.BgTaskDone || uncDone.Succeeded != 1 || uncDone.Meta["strm_synced"] != float64(0) {
		t.Fatalf("expected rootUnc succeeded=1 with strm_synced=0, got %+v", uncDone)
	}
	if _, err := os.Stat(filepath.Join(uncDir, "SSIS-001", "SSIS-001.zh-Hans.srt")); err != nil {
		t.Fatalf("expected local subtitle in rootUnc: %v", err)
	}
	uncStrm := filepath.Join(strmRoot, strm.CategorySubdirName(savedCfg, "uncensored"), "SSIS-001", "SSIS-001.zh-Hans.srt")
	if _, err := os.Stat(uncStrm); !os.IsNotExist(err) {
		t.Fatalf("expected no STRM mirror when sync_strm=false, stat err=%v", err)
	}

	// 3. Re-running on rootUnc now has 0 missing subtitle items -> 200 OK with status=="done".
	resp, raw = env.doJSON(t, http.MethodPost, "/api/subtitles/backfill-all/start", map[string]any{
		"root_id":     rootUnc.ID,
		"interval_ms": -1,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("0-missing backfill status=%d, want 200; body=%s", resp.StatusCode, raw)
	}
	var emptySnap engine.BgTaskSnapshot
	if err := json.Unmarshal(raw, &emptySnap); err != nil {
		t.Fatalf("unmarshal emptySnap: %v", err)
	}
	if emptySnap.Kind != engine.BgKindSubtitleBackfill || emptySnap.Status != engine.BgTaskDone || emptySnap.Total != 0 || emptySnap.Running {
		t.Fatalf("unexpected 0-missing snapshot: %+v", emptySnap)
	}
}

func TestSubtitleBackfillAll_ValidationAndTranslatorDisabled(t *testing.T) {
	subRegFactory := func(config.AppConfig) *subtitle.Registry {
		reg := subtitle.NewRegistry()
		reg.Register(stubSubtitleCenterProvider{name: "mocksub"})
		return reg
	}
	env, _, localRoot, _ := setupSubtitleBackfillEnv(t, subRegFactory, false)

	abpDir := filepath.Join(localRoot, "ABP-200")
	if err := os.MkdirAll(abpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(abpDir, "ABP-200.mp4"), []byte("video-payload-123456"), 0o644); err != nil {
		t.Fatal(err)
	}
	seedLocalMediaRoot(t, env, "Validation Root", "jav", localRoot)

	// 1. Translator disabled + auto_translate=true -> 400 Bad Request.
	resp, raw := env.doJSON(t, http.MethodPost, "/api/subtitles/backfill-all/start", map[string]any{
		"auto_translate": true,
		"translate_mode": "zh-Hans",
		"interval_ms":    -1,
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "尚未启用翻译器") {
		t.Fatalf("expected 400 when translator disabled with auto_translate=true, got status=%d body=%s", resp.StatusCode, raw)
	}

	// 2. Invalid translate_mode -> 400 Bad Request.
	resp, raw = env.doJSON(t, http.MethodPost, "/api/subtitles/backfill-all/start", map[string]any{
		"translate_mode": "invalid-mode",
		"interval_ms":    -1,
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid translate_mode, got status=%d body=%s", resp.StatusCode, raw)
	}

	// 3. auto_translate=false on a JA-only item -> not_found (does not download foreign sub without auto_translate).
	resp, raw = env.doJSON(t, http.MethodPost, "/api/subtitles/backfill-all/start", map[string]any{
		"auto_translate": false,
		"interval_ms":    -1,
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 with auto_translate=false, got status=%d body=%s", resp.StatusCode, raw)
	}
	doneSnap := waitBgTaskDone(t, env, engine.BgKindSubtitleBackfill)
	if doneSnap.Status != engine.BgTaskDone || doneSnap.Succeeded != 0 || doneSnap.Failed != 0 || doneSnap.Meta["not_found"] != float64(1) {
		t.Fatalf("expected JA-only item to be not_found when auto_translate=false, got %+v", doneSnap)
	}
}

type blockingSubtitleProvider struct {
	name    string
	once    sync.Once
	started chan struct{}
}

func (p *blockingSubtitleProvider) Name() string { return p.name }

func (p *blockingSubtitleProvider) Search(ctx context.Context, _ subtitle.Query) ([]subtitle.Result, error) {
	p.once.Do(func() { close(p.started) })
	<-ctx.Done()
	return nil, ctx.Err()
}

func (p *blockingSubtitleProvider) Download(_ context.Context, _ subtitle.Result) ([]byte, string, error) {
	return nil, "", fmt.Errorf("unexpected download")
}

func TestSubtitleBackfillAll_ConflictAndCancel(t *testing.T) {
	prov := &blockingSubtitleProvider{
		name:    "slowmock",
		started: make(chan struct{}),
	}
	subRegFactory := func(config.AppConfig) *subtitle.Registry {
		reg := subtitle.NewRegistry()
		reg.Register(prov)
		return reg
	}
	env, _, localRoot, _ := setupSubtitleBackfillEnv(t, subRegFactory, false)

	for _, num := range []string{"SLOW-001", "SLOW-002", "SLOW-003"} {
		dir := filepath.Join(localRoot, num)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, num+".mp4"), []byte("video-payload-123456"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	seedLocalMediaRoot(t, env, "Slow Root", "jav", localRoot)

	// 1. Start task -> 202 Accepted.
	resp, raw := env.doJSON(t, http.MethodPost, "/api/subtitles/backfill-all/start", map[string]any{
		"interval_ms": 50,
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("first start status=%d body=%s", resp.StatusCode, raw)
	}

	// Wait until worker is actively inside Search so the background task is guaranteed running.
	select {
	case <-prov.started:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for slow subtitle provider to start")
	}

	// 2. Concurrent duplicate start -> 409 Conflict with running snapshot.
	conflictResp, conflictRaw := env.doJSON(t, http.MethodPost, "/api/subtitles/backfill-all/start", map[string]any{
		"interval_ms": 50,
	})
	if conflictResp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate start status=%d, want 409; body=%s", conflictResp.StatusCode, conflictRaw)
	}
	var conflictSnap engine.BgTaskSnapshot
	if err := json.Unmarshal(conflictRaw, &conflictSnap); err != nil {
		t.Fatalf("unmarshal conflictSnap: %v", err)
	}
	if !conflictSnap.Running || conflictSnap.Kind != engine.BgKindSubtitleBackfill {
		t.Fatalf("expected running BgKindSubtitleBackfill snapshot on 409, got %+v", conflictSnap)
	}

	// 3. Cancel via POST /api/tasks/bg/subtitle_backfill/cancel -> graceful cancellation.
	cancelResp, cancelRaw := env.doJSON(t, http.MethodPost, "/api/tasks/bg/subtitle_backfill/cancel", nil)
	if cancelResp.StatusCode != http.StatusOK {
		t.Fatalf("cancel status=%d body=%s", cancelResp.StatusCode, cancelRaw)
	}
	var cancelBody struct {
		OK        bool `json:"ok"`
		Cancelled bool `json:"cancelled"`
	}
	if err := json.Unmarshal(cancelRaw, &cancelBody); err != nil || !cancelBody.OK || !cancelBody.Cancelled {
		t.Fatalf("expected ok=true cancelled=true from cancel endpoint, body=%s err=%v", cancelRaw, err)
	}

	doneSnap := waitBgTaskDone(t, env, engine.BgKindSubtitleBackfill)
	if doneSnap.Running || doneSnap.Status != engine.BgTaskCancelled {
		t.Fatalf("expected cancelled terminal snapshot, got %+v", doneSnap)
	}
	if doneSnap.Done >= doneSnap.Total || !strings.Contains(doneSnap.Message, "已取消") {
		t.Fatalf("expected partial progress and cancelled message, got %+v", doneSnap)
	}
}
