package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/library"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

type mockMediaProber struct{}

func (mockMediaProber) ProbeMediaInfo(_ context.Context, _ *storage.DownloadSource) (*cover.MediaProbeInfo, error) {
	return &cover.MediaProbeInfo{
		Width:    3840,
		Height:   2160,
		Codec:    "hevc",
		Bitrate:  15_000_000,
		Duration: 3600,
	}, nil
}

type mockSubtitleOnlineProvider struct{}

func (mockSubtitleOnlineProvider) Name() string { return "mocksub" }
func (mockSubtitleOnlineProvider) Search(_ context.Context, q subtitle.Query) ([]subtitle.Result, error) {
	return []subtitle.Result{{
		Provider:    "mocksub",
		ID:          "sub1",
		Title:       q.Number + " Chinese",
		Lang:        "zh-Hans",
		Filename:    q.Number + ".zh.srt",
		DownloadURL: "https://example.com/sub1.srt",
		Score:       9.9,
	}}, nil
}
func (mockSubtitleOnlineProvider) Download(_ context.Context, _ subtitle.Result) ([]byte, string, error) {
	return []byte("1\n00:00:01,000 --> 00:00:03,000\n中文字幕测试\n"), "SSIS-001.zh.srt", nil
}

func makeTestJPEGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 120, G: 80, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMediaLibraryEndToEnd(t *testing.T) {
	localRoot := t.TempDir()
	workDir := filepath.Join(localRoot, "SSIS-001")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	videoData := []byte("0123456789ABCDEFGHIJ")
	if err := os.WriteFile(filepath.Join(workDir, "SSIS-001.mp4"), videoData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "SSIS-001.zh.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\n你好\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "movie.nfo"), []byte(`<?xml version="1.0" encoding="UTF-8"?><movie><title>Old Title</title><num>SSIS-001</num><custom_tag>keep-me</custom_tag></movie>`), 0o644); err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	prov := &apiMockScraperProvider{name: "FANZA"}
	scraperFactory := func(cfg config.AppConfig) (*scraper.Engine, error) {
		se, err := scraper.New(scraper.Config{TimeoutSec: 5, ProviderPriority: []string{"FANZA"}})
		if err != nil {
			return nil, err
		}
		se.Register(prov)
		return se, nil
	}
	subReg := func(config.AppConfig) *subtitle.Registry {
		reg := subtitle.NewRegistry()
		reg.Register(mockSubtitleOnlineProvider{})
		return reg
	}

	eng := engine.New(database, engine.NewHub(),
		engine.WithScraperFactory(scraperFactory),
		engine.WithOpDelayOverride(0, 0),
	)
	libSvc := library.New(database, eng.CoverService(), storage.NewClientFromConfig, library.Options{
		DataDir:          dataDir,
		ScraperFactory:   scraperFactory,
		Prober:           mockMediaProber{},
		SubtitleRegistry: subReg,
	})
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithLibraryService(libSvc), WithScraperFactory(scraperFactory))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(srv.Close)
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	env := &testEnv{db: database, srv: srv, httpTS: ts, client: &http.Client{Jar: jar, Timeout: 5 * time.Second}}
	env.login(t, "secret")

	configureStorage(t, env, map[string]any{
		"backend":    "local",
		"local_root": localRoot,
		"engine": map[string]any{
			"op_delay_min_sec": 0,
			"op_delay_max_sec": 0,
		},
		"artwork": map[string]any{
			"enabled": true,
			"mode":    "cloud",
		},
	})

	// 1. Roots CRUD & Scan
	resp, raw := env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
		"name":        "Local JAV",
		"category_id": "jav",
		"backend":     "local",
		"root_kind":   "library",
		"root_path":   localRoot,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create root status=%d body=%s", resp.StatusCode, raw)
	}
	var root db.LibraryRoot
	_ = json.Unmarshal(raw, &root)

	resp, raw = env.doJSON(t, http.MethodPut, fmt.Sprintf("/api/media/roots/%d", root.ID), map[string]any{
		"name": "Local JAV Updated",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["name"] != "Local JAV Updated" {
		t.Fatalf("update root status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/roots/%d/scan", root.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scan root status=%d body=%s", resp.StatusCode, raw)
	}

	// 2. List & Get Media Item
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/items?q=SSIS-001", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list items status=%d body=%s", resp.StatusCode, raw)
	}
	listMap := decodeMap(t, raw)
	itemsArr := listMap["items"].([]any)
	if len(itemsArr) != 1 {
		t.Fatalf("expected 1 media item, got %s", raw)
	}
	itemID := int64(itemsArr[0].(map[string]any)["id"].(float64))

	// 3. Patch metadata + Lock field + Rescrape preserving locked title & unknown NFO tag
	resp, raw = env.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/media/items/%d", itemID), map[string]any{
		"title":       "Locked Custom Title",
		"lock_fields": []string{"title"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch item status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/nfo", itemID), nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "keep-me") {
		t.Fatalf("get nfo status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/items/%d/rescrape", itemID), map[string]any{
		"number":           "SSIS-001",
		"download_artwork": false,
		"write_nfo":        true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rescrape item status=%d body=%s", resp.StatusCode, raw)
	}
	detail := decodeMap(t, raw)["item"].(map[string]any)["item"].(map[string]any)
	if detail["title"] != "Locked Custom Title" {
		t.Fatalf("locked title was overwritten on rescrape: %v", detail["title"])
	}

	// 4. Probe + Batch Probe + Batch Rescrape
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/items/%d/probe", itemID), nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["quality_tier"] != "4K" {
		t.Fatalf("probe item status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/media/batch/probe", map[string]any{"item_ids": []int64{itemID}})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["succeeded"].(float64) != 1 {
		t.Fatalf("batch probe status=%d body=%s", resp.StatusCode, raw)
	}

	// 5. Artwork upload, get, crop, watermark
	jpgBytes := makeTestJPEGBytes(t, 800, 600)
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("kind", "poster")
	fw, _ := mw.CreateFormFile("file", "poster.jpg")
	_, _ = fw.Write(jpgBytes)
	_ = mw.Close()
	upReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/media/items/%d/artwork/upload", ts.URL, itemID), &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("X-Requested-With", "KuraKeep")
	upResp, err := env.client.Do(upReq)
	if err != nil || upResp.StatusCode != http.StatusOK {
		t.Fatalf("artwork upload failed: err=%v resp=%v", err, upResp)
	}
	upResp.Body.Close()

	resp, gotPoster := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/artwork/poster", itemID), nil)
	if resp.StatusCode != http.StatusOK || len(gotPoster) == 0 {
		t.Fatalf("get artwork/poster status=%d", resp.StatusCode)
	}
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/items/%d/artwork/crop", itemID), map[string]any{
		"x": 10, "y": 10, "w": 300, "h": 450,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("artwork crop status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/items/%d/artwork/watermark", itemID), map[string]any{
		"badges": []string{"4K", "SUB"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("artwork watermark status=%d body=%s", resp.StatusCode, raw)
	}

	// 6. Subtitles list, preview, edit, online search, download
	resp, raw = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/subtitles", itemID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list subtitles status=%d body=%s", resp.StatusCode, raw)
	}
	subs := decodeMap(t, raw)["items"].([]any)
	if len(subs) == 0 {
		t.Fatalf("expected at least 1 subtitle: %s", raw)
	}
	subID := int64(subs[0].(map[string]any)["id"].(float64))

	resp, raw = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/subtitles/%d", itemID, subID), nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "你好") {
		t.Fatalf("get subtitle preview status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPut, fmt.Sprintf("/api/media/items/%d/subtitles/%d", itemID, subID), map[string]any{
		"text": "1\n00:00:01,000 --> 00:00:02,000\n已编辑字幕\n",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update subtitle status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/items/%d/subtitles/search", itemID), map[string]any{
		"number": "SSIS-001",
	})
	if resp.StatusCode != http.StatusOK || len(decodeMap(t, raw)["items"].([]any)) != 1 {
		t.Fatalf("search online subtitles status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/items/%d/subtitles/download", itemID), map[string]any{
		"provider": "mocksub",
		"id":       "sub1",
		"lang":     "zh-Hans",
		"filename": "SSIS-001.zh.srt",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download subtitle status=%d body=%s", resp.StatusCode, raw)
	}

	// 7. Stream HTTP Range request
	streamReq, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/api/media/items/%d/stream", ts.URL, itemID), nil)
	streamReq.Header.Set("Range", "bytes=0-9")
	streamResp, err := env.client.Do(streamReq)
	if err != nil {
		t.Fatal(err)
	}
	streamBytes, _ := io.ReadAll(streamResp.Body)
	streamResp.Body.Close()
	if streamResp.StatusCode != http.StatusPartialContent || string(streamBytes) != "0123456789" {
		t.Fatalf("stream range status=%d body=%q", streamResp.StatusCode, string(streamBytes))
	}

	// 8. Reorganize dry-run + Backfill + Scrape Jobs + Organize Plans
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/items/%d/reorganize", itemID), map[string]any{
		"mode":    "inplace",
		"dry_run": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reorganize dry_run status=%d body=%s", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/backfill/summary", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("backfill summary status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/api/media/backfill/run", map[string]any{
		"item_ids": []int64{itemID},
		"kinds":    []string{"nfo"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("backfill run status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/backfill/status", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("backfill status=%d body=%s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/scrape/jobs", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list scrape jobs status=%d body=%s", resp.StatusCode, raw)
	}
	jobsArr := decodeMap(t, raw)["items"].([]any)
	if len(jobsArr) > 0 {
		jid := int64(jobsArr[0].(map[string]any)["id"].(float64))
		resp, _ = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/scrape/jobs/%d/retry", jid), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("retry scrape job status=%d", resp.StatusCode)
		}
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/organize/plans", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list organize plans status=%d body=%s", resp.StatusCode, raw)
	}

	// 9. Root deletion safety: delete_files without confirm -> 400; without delete_files -> 200 preserving disk files
	resp, _ = env.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/media/roots/%d?delete_files=true", root.ID), nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("delete root without confirm status=%d, want 400", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/media/roots/%d", root.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete root index-only status=%d", resp.StatusCode)
	}
	if _, statErr := os.Stat(filepath.Join(workDir, "SSIS-001.mp4")); statErr != nil {
		t.Fatalf("index-only root deletion touched media file on disk: %v", statErr)
	}
}

func TestMediaNFODeliveryStatusAndIndexedOnlyRootDelete(t *testing.T) {
	localRoot := t.TempDir()
	workDir := filepath.Join(localRoot, "Actors", "SSIS-888")
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.WriteFile(filepath.Join(workDir, "SSIS-888.mp4"), []byte("video-888"), 0o644)

	personalNote := filepath.Join(localRoot, "personal", "note.txt")
	recycleFile := filepath.Join(localRoot, ".kurakeep_recycle", "restore.txt")
	_ = os.MkdirAll(filepath.Dir(personalNote), 0o755)
	_ = os.MkdirAll(filepath.Dir(recycleFile), 0o755)
	_ = os.WriteFile(personalNote, []byte("keep-personal"), 0o644)
	_ = os.WriteFile(recycleFile, []byte("keep-recycle"), 0o644)

	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	eng := engine.New(database, engine.NewHub(), engine.WithOpDelayOverride(0, 0))
	libSvc := library.New(database, eng.CoverService(), storage.NewClientFromConfig, library.Options{DataDir: dataDir})
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithLibraryService(libSvc))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(srv.Close)
	t.Cleanup(ts.Close)

	env := &testEnv{db: database, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")

	// Start with local_strm mode targeting a regular file -> NFO delivery fails with warning while DB saves!
	blockedStrmRoot := filepath.Join(t.TempDir(), "blocked-strm-file")
	_ = os.WriteFile(blockedStrmRoot, []byte("not-a-directory"), 0o644)
	configureStorage(t, env, map[string]any{
		"backend":    "local",
		"local_root": localRoot,
		"engine":     map[string]any{"op_delay_min_sec": 0, "op_delay_max_sec": 0},
		"artwork":    map[string]any{"enabled": true, "mode": "local_strm", "metadata_root": blockedStrmRoot},
		"cover":      map[string]any{"mode": "local_strm", "local_strm_root": blockedStrmRoot},
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
		"name":        "Safe Root",
		"category_id": "jav",
		"backend":     "local",
		"root_kind":   "library",
		"root_path":   localRoot,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create root: %d %s", resp.StatusCode, raw)
	}
	var root db.LibraryRoot
	_ = json.Unmarshal(raw, &root)

	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/roots/%d/scan", root.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scan root: %d %s", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/items?q=SSIS-888", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list items: %d %s", resp.StatusCode, raw)
	}
	itemID := int64(decodeMap(t, raw)["items"].([]any)[0].(map[string]any)["id"].(float64))

	xmlPayload := `<?xml version="1.0" encoding="UTF-8"?><movie><title>API NFO Test</title><num>SSIS-888</num></movie>`
	resp, raw = env.doJSON(t, http.MethodPut, fmt.Sprintf("/api/media/items/%d/nfo", itemID), map[string]any{
		"xml": xmlPayload,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT nfo failed: %d %s", resp.StatusCode, raw)
	}
	deliv, ok := decodeMap(t, raw)["nfo_delivery"].(map[string]any)
	if !ok || deliv["saved_to_db"] != true || deliv["status"] != "failed" || deliv["retryable"] != true {
		t.Fatalf("expected failed retryable nfo_delivery, got %s", raw)
	}

	// Switch to cloud mode and retry PUT nfo -> synced!
	configureStorage(t, env, map[string]any{
		"artwork": map[string]any{"enabled": true, "mode": "cloud", "metadata_root": ""},
		"cover":   map[string]any{"mode": "cloud", "local_strm_root": ""},
	})
	resp, raw = env.doJSON(t, http.MethodPut, fmt.Sprintf("/api/media/items/%d/nfo", itemID), map[string]any{
		"xml": xmlPayload,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry PUT nfo failed: %d %s", resp.StatusCode, raw)
	}
	delivOK, ok := decodeMap(t, raw)["nfo_delivery"].(map[string]any)
	if !ok || delivOK["status"] != "synced" || delivOK["retryable"] != false {
		t.Fatalf("expected synced nfo_delivery on retry, got %s", raw)
	}

	// Stale/incomplete confirmation must fail with 409 Conflict and delete zero files.
	resp, raw = env.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/media/roots/%d?delete_files=true&confirm=true", root.ID), nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("missing preview confirmation status=%d, want 409 (%s)", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/roots/%d/delete-preview", root.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete-preview failed: %d %s", resp.StatusCode, raw)
	}
	var preview library.RemoveRootPreview
	if err := json.Unmarshal(raw, &preview); err != nil || preview.ConfirmManifestVersion == "" {
		t.Fatalf("invalid delete-preview response: %s err=%v", raw, err)
	}

	// Confirmed delete_files=true with matching preview metadata deletes indexed SSIS-888 files & empty Actors dir,
	// while preserving personal/note.txt and .kurakeep_recycle/restore.txt!
	resp, raw = env.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/media/roots/%d", root.ID), map[string]any{
		"delete_files":             true,
		"delete_index_items":       true,
		"confirm":                  true,
		"confirm_storage_scope":    preview.ConfirmStorageScope,
		"confirm_root_path":        preview.ConfirmRootPath,
		"confirm_manifest_version": preview.ConfirmManifestVersion,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("confirmed delete root failed: %d %s", resp.StatusCode, raw)
	}
	if _, err := os.Stat(workDir); !os.IsNotExist(err) {
		t.Fatalf("expected indexed item dir %q removed, err=%v", workDir, err)
	}
	if _, err := os.Stat(personalNote); err != nil {
		t.Fatalf("unindexed personal/note.txt must be preserved: %v", err)
	}
	if _, err := os.Stat(recycleFile); err != nil {
		t.Fatalf(".kurakeep_recycle/restore.txt must be preserved: %v", err)
	}
}

func TestMediaRootEditAndNFOMultiWorkAndRetryPreservation(t *testing.T) {
	localRoot := t.TempDir()
	moviesDir := filepath.Join(localRoot, "Movies")
	secondDir := filepath.Join(localRoot, "Second")
	multiDir := filepath.Join(secondDir, "SharedPair")
	_ = os.MkdirAll(filepath.Join(moviesDir, "M1"), 0o755)
	_ = os.MkdirAll(multiDir, 0o755)
	_ = os.WriteFile(filepath.Join(moviesDir, "M1", "SSIS-001.mp4"), []byte("m1"), 0o644)
	_ = os.WriteFile(filepath.Join(multiDir, "SSIS-101.mp4"), []byte("v1"), 0o644)
	_ = os.WriteFile(filepath.Join(multiDir, "ABP-202.mp4"), []byte("v2"), 0o644)
	_ = os.WriteFile(filepath.Join(multiDir, "movie.nfo"), []byte(`<movie><title>Shared</title></movie>`), 0o644)

	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	eng := engine.New(database, engine.NewHub(), engine.WithOpDelayOverride(0, 0))
	libSvc := library.New(database, eng.CoverService(), storage.NewClientFromConfig, library.Options{DataDir: dataDir})
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithLibraryService(libSvc))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(srv.Close)
	t.Cleanup(ts.Close)

	env := &testEnv{db: database, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend":    "local",
		"local_root": localRoot,
		"engine":     map[string]any{"op_delay_min_sec": 0, "op_delay_max_sec": 0},
		"artwork":    map[string]any{"enabled": true, "mode": "cloud"},
		"cover":      map[string]any{"mode": "cloud"},
	})

	// 1. Create root at /Movies, scan, then PUT edit to /Second -> same ID, 1 root, stale items detached
	resp, raw := env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
		"name":        "MovRoot",
		"category_id": "jav",
		"backend":     "local",
		"root_kind":   "library",
		"root_path":   "/Movies",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create root: %d %s", resp.StatusCode, raw)
	}
	var root db.LibraryRoot
	_ = json.Unmarshal(raw, &root)
	resp, _ = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/roots/%d/scan", root.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scan /Movies: %d", resp.StatusCode)
	}

	resp, raw = env.doJSON(t, http.MethodPut, fmt.Sprintf("/api/media/roots/%d", root.ID), map[string]any{
		"root_path": "/Second",
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["root_path"] != "/Second" || decodeMap(t, raw)["id"] != float64(root.ID) {
		t.Fatalf("PUT edit root failed: %d %s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/roots", nil)
	if len(decodeMap(t, raw)["items"].([]any)) != 1 {
		t.Fatalf("expected single root row after path edit, got %s", raw)
	}

	// 2. Scan /Second -> 2 works in SharedPair; editing SSIS-101 NFO writes SSIS-101.nfo without overwriting movie.nfo
	resp, _ = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/roots/%d/scan", root.ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scan /Second: %d", resp.StatusCode)
	}
	resp, raw = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items?root_id=%d&q=SSIS-101", root.ID), nil)
	itemID := int64(decodeMap(t, raw)["items"].([]any)[0].(map[string]any)["id"].(float64))

	resp, raw = env.doJSON(t, http.MethodPut, fmt.Sprintf("/api/media/items/%d/nfo", itemID), map[string]any{
		"xml": `<?xml version="1.0" encoding="UTF-8"?><movie><title>Only SSIS-101</title><num>SSIS-101</num></movie>`,
	})
	if resp.StatusCode != http.StatusOK || decodeMap(t, raw)["nfo_delivery"].(map[string]any)["status"] != "synced" {
		t.Fatalf("PUT multi-work NFO failed: %d %s", resp.StatusCode, raw)
	}
	if b, err := os.ReadFile(filepath.Join(multiDir, "SSIS-101.nfo")); err != nil || !strings.Contains(string(b), "Only SSIS-101") {
		t.Fatalf("expected SSIS-101.nfo written, got %q err=%v", string(b), err)
	}
	if shared, _ := os.ReadFile(filepath.Join(multiDir, "movie.nfo")); string(shared) != `<movie><title>Shared</title></movie>` {
		t.Fatalf("shared movie.nfo was mutated: %q", string(shared))
	}

	// 3. When NFO delivery fails (mode="metadata_dir" with empty metadata_root -> status="failed", retryable=true), GET /nfo returns edited DB XML instead of old disk XML!
	resp, raw = env.doJSON(t, http.MethodPut, "/api/config", map[string]any{
		"artwork": map[string]any{"enabled": true, "mode": "metadata_dir", "metadata_root": ""},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/config metadata_dir failed: %d %s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPut, fmt.Sprintf("/api/media/items/%d/nfo", itemID), map[string]any{
		"xml": `<?xml version="1.0" encoding="UTF-8"?><movie><title>Pending Retry XML</title><num>SSIS-101</num></movie>`,
	})
	nd, _ := decodeMap(t, raw)["nfo_delivery"].(map[string]any)
	if resp.StatusCode != http.StatusOK || nd["status"] != "failed" || nd["retryable"] != true {
		t.Fatalf("expected retryable failed NFO delivery: %d %s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/nfo", itemID), nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "Pending Retry XML") {
		t.Fatalf("expected GET /nfo to return pending edited XML, got %s", raw)
	}
	if onDisk, _ := os.ReadFile(filepath.Join(multiDir, "SSIS-101.nfo")); !strings.Contains(string(onDisk), "Only SSIS-101") {
		t.Fatalf("expected disk SSIS-101.nfo unchanged while cached_only, got %q", string(onDisk))
	}
}

func TestMediaV204DeletePreviewStaleBudgetAndQueryConfirm(t *testing.T) {
	localRoot := t.TempDir()
	for _, rel := range []string{
		"Movies/SSIS-001/SSIS-001.mp4",
		"Movies/SSIS-002/SSIS-002.mp4",
		"Other/ABP-111/ABP-111.mp4",
		"Other/ABP-112/ABP-112.mp4",
	} {
		full := filepath.Join(localRoot, rel)
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		_ = os.WriteFile(full, []byte("video"), 0o644)
	}

	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	eng := engine.New(database, engine.NewHub(), engine.WithOpDelayOverride(0, 0))
	libSvc := library.New(database, eng.CoverService(), storage.NewClientFromConfig, library.Options{DataDir: dataDir})
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithLibraryService(libSvc))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(srv.Close)
	t.Cleanup(ts.Close)

	env := &testEnv{db: database, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend":    "local",
		"local_root": localRoot,
		"engine":     map[string]any{"op_delay_min_sec": 0, "op_delay_max_sec": 0},
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
		"name": "Movies", "category_id": "jav", "backend": "local", "root_kind": "library", "root_path": "/Movies",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create root failed: %d %s", resp.StatusCode, raw)
	}
	rootID := int64(decodeMap(t, raw)["id"].(float64))
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/roots/%d/scan", rootID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scan root failed: %d %s", resp.StatusCode, raw)
	}

	// Both /media/roots/{id}/delete-preview and /library/roots/{id}/delete-preview must return identical preview metadata.
	resp, rawPreview1 := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/roots/%d/delete-preview", rootID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("media delete-preview failed: %d %s", resp.StatusCode, rawPreview1)
	}
	resp, rawPreview2 := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/library/roots/%d/delete-preview", rootID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("library alias delete-preview failed: %d %s", resp.StatusCode, rawPreview2)
	}
	prev1 := decodeMap(t, rawPreview1)
	prev2 := decodeMap(t, rawPreview2)
	if prev1["confirm_root_path"] != "/Movies" || prev1["confirm_manifest_version"] != prev2["confirm_manifest_version"] || int(prev1["ops_needed"].(float64)) != 4 || int(prev1["tracked_file_count"].(float64)) != 2 {
		t.Fatalf("unexpected previews: %v / %v", prev1, prev2)
	}

	// Missing confirm fields -> HTTP 409, zero files deleted.
	resp, raw = env.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/media/roots/%d?delete_files=true&confirm=true", rootID), nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on missing confirm metadata, got %d %s", resp.StatusCode, raw)
	}
	if _, statErr := os.Stat(filepath.Join(localRoot, "Movies", "SSIS-001", "SSIS-001.mp4")); statErr != nil {
		t.Fatalf("SSIS-001.mp4 must not be deleted on 409: %v", statErr)
	}

	// Mutate root to /Other and scan; old preview for /Movies sent via query params must return 409!
	resp, raw = env.doJSON(t, http.MethodPut, fmt.Sprintf("/api/media/roots/%d", rootID), map[string]any{
		"name": "Other", "root_path": "/Other",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT root failed: %d %s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/roots/%d/scan", rootID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scan /Other failed: %d %s", resp.StatusCode, raw)
	}
	staleQ := fmt.Sprintf("/api/media/roots/%d?delete_files=true&delete_index_items=true&confirm=true&confirm_storage_scope=%s&confirm_root_path=%s&confirm_manifest_version=%s",
		rootID,
		url.QueryEscape(prev1["confirm_storage_scope"].(string)),
		url.QueryEscape(prev1["confirm_root_path"].(string)),
		url.QueryEscape(prev1["confirm_manifest_version"].(string)),
	)
	resp, raw = env.doJSON(t, http.MethodDelete, staleQ, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on stale confirm preview, got %d %s", resp.StatusCode, raw)
	}
	if _, statErr := os.Stat(filepath.Join(localRoot, "Other", "ABP-111", "ABP-111.mp4")); statErr != nil {
		t.Fatalf("ABP-111.mp4 must not be deleted by stale preview: %v", statErr)
	}

	// Set MaxOpsPerRun=1 -> fresh preview shows exceeds_budget=true, DELETE returns 409 and deletes 0 files.
	configureStorage(t, env, map[string]any{
		"engine": map[string]any{"op_delay_min_sec": 0, "op_delay_max_sec": 0, "max_ops_per_run": 1},
	})
	resp, rawOtherPrev := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/roots/%d/delete-preview", rootID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fresh /Other delete-preview failed: %d %s", resp.StatusCode, rawOtherPrev)
	}
	otherPrev := decodeMap(t, rawOtherPrev)
	if otherPrev["exceeds_budget"] != true || int(otherPrev["ops_needed"].(float64)) != 4 || int(otherPrev["max_ops_per_run"].(float64)) != 1 {
		t.Fatalf("expected exceeds_budget=true preview, got %v", otherPrev)
	}
	resp, raw = env.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/media/roots/%d", rootID), map[string]any{
		"delete_files":             true,
		"delete_index_items":       true,
		"confirm":                  true,
		"confirm_storage_scope":    otherPrev["confirm_storage_scope"],
		"confirm_root_path":        otherPrev["confirm_root_path"],
		"confirm_manifest_version": otherPrev["confirm_manifest_version"],
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on budget abort, got %d %s", resp.StatusCode, raw)
	}
	if _, statErr := os.Stat(filepath.Join(localRoot, "Other", "ABP-111", "ABP-111.mp4")); statErr != nil {
		t.Fatalf("ABP-111.mp4 must survive budget abort: %v", statErr)
	}

	// Lift budget limit and confirm via query parameters -> HTTP 200 deletes tracked files and root.
	configureStorage(t, env, map[string]any{
		"engine": map[string]any{"op_delay_min_sec": 0, "op_delay_max_sec": 0, "max_ops_per_run": 60},
	})
	freshQ := fmt.Sprintf("/api/media/roots/%d?delete_files=true&delete_index_items=true&confirm=true&confirm_storage_scope=%s&confirm_root_path=%s&confirm_manifest_version=%s",
		rootID,
		url.QueryEscape(otherPrev["confirm_storage_scope"].(string)),
		url.QueryEscape(otherPrev["confirm_root_path"].(string)),
		url.QueryEscape(otherPrev["confirm_manifest_version"].(string)),
	)
	resp, raw = env.doJSON(t, http.MethodDelete, freshQ, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fresh query-confirmed delete failed: %d %s", resp.StatusCode, raw)
	}
	if _, statErr := os.Stat(filepath.Join(localRoot, "Other", "ABP-111", "ABP-111.mp4")); !os.IsNotExist(statErr) {
		t.Fatalf("expected ABP-111.mp4 deleted, got %v", statErr)
	}
}

func TestMediaV204StorageMismatch409AndCrossRootReorganize(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	for _, root := range []string{rootA, rootB} {
		dir := filepath.Join(root, "Movies", "SSIS-001")
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "SSIS-001.mp4"), []byte("video-"+filepath.Base(root)), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "SSIS-001.zh.srt"), []byte("1\n00:00:00,000 --> 00:00:01,000\nSub\n"), 0o644)
	}
	_ = os.WriteFile(filepath.Join(rootA, "Movies", "SSIS-001", "movie.nfo"), []byte("<movie><title>RootA</title><num>SSIS-001</num></movie>"), 0o644)
	nfoBPath := filepath.Join(rootB, "Movies", "SSIS-001", "movie.nfo")
	_ = os.WriteFile(nfoBPath, []byte("<movie><title>RootB</title><num>SSIS-001</num></movie>"), 0o644)
	_ = os.MkdirAll(filepath.Join(rootA, "NewLibrary"), 0o755)

	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	eng := engine.New(database, engine.NewHub(), engine.WithOpDelayOverride(0, 0))
	libSvc := library.New(database, eng.CoverService(), storage.NewClientFromConfig, library.Options{DataDir: dataDir})
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithLibraryService(libSvc))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(srv.Close)
	t.Cleanup(ts.Close)

	env := &testEnv{db: database, srv: srv, httpTS: ts, client: newJarClient(t)}
	env.login(t, "secret")
	configureStorage(t, env, map[string]any{
		"backend":    "local",
		"local_root": rootA,
		"engine":     map[string]any{"op_delay_min_sec": 0, "op_delay_max_sec": 0},
		"artwork":    map[string]any{"enabled": true, "mode": "cloud"},
		"cover":      map[string]any{"mode": "cloud"},
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
		"name": "Movies", "category_id": "jav", "backend": "local", "root_kind": "library", "root_path": "/Movies",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create root1 failed: %d %s", resp.StatusCode, raw)
	}
	root1ID := int64(decodeMap(t, raw)["id"].(float64))
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/roots/%d/scan", root1ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scan root1 failed: %d %s", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/items?q=SSIS-001", nil)
	items := decodeMap(t, raw)["items"].([]any)
	itemID := int64(items[0].(map[string]any)["id"].(float64))

	resp, raw = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/subtitles", itemID), nil)
	subs := decodeMap(t, raw)["items"].([]any)
	subID := int64(subs[0].(map[string]any)["id"].(float64))

	// Save rating=9 before storage switch.
	resp, raw = env.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/media/items/%d", itemID), map[string]any{"user_rating": 9})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH rating failed: %d %s", resp.StatusCode, raw)
	}

	// Switch local_root to rootB -> all item read/write APIs must return 409 Conflict!
	configureStorage(t, env, map[string]any{"local_root": rootB})
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, fmt.Sprintf("/api/media/items/%d/nfo", itemID), nil},
		{http.MethodPut, fmt.Sprintf("/api/media/items/%d/nfo", itemID), map[string]any{"xml": "<movie><title>Hack</title></movie>"}},
		{http.MethodPatch, fmt.Sprintf("/api/media/items/%d", itemID), map[string]any{"title": "Hack"}},
		{http.MethodGet, fmt.Sprintf("/api/media/items/%d/subtitles/%d", itemID, subID), nil},
		{http.MethodPut, fmt.Sprintf("/api/media/items/%d/subtitles/%d", itemID, subID), map[string]any{"text": "1\n00:00:00,000 --> 00:00:01,000\nHack\n"}},
		{http.MethodPost, fmt.Sprintf("/api/media/items/%d/reorganize", itemID), map[string]any{"mode": "move"}},
		{http.MethodPost, fmt.Sprintf("/api/media/items/%d/probe", itemID), nil},
		{http.MethodGet, fmt.Sprintf("/api/media/items/%d/stream", itemID), nil},
	} {
		r, b := env.doJSON(t, tc.method, tc.path, tc.body)
		if r.StatusCode != http.StatusConflict {
			t.Fatalf("%s %s expected 409 Conflict on storage mismatch, got %d %s", tc.method, tc.path, r.StatusCode, b)
		}
	}
	if b, _ := os.ReadFile(nfoBPath); !strings.Contains(string(b), "RootB") {
		t.Fatalf("rootB movie.nfo must remain untouched, got %q", string(b))
	}

	// Switch back to rootA, add /NewLibrary root, reorganize across roots, and rescan both roots.
	configureStorage(t, env, map[string]any{"local_root": rootA})
	resp, raw = env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
		"name": "NewLibrary", "category_id": "jav", "backend": "local", "root_kind": "library", "root_path": "/NewLibrary",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create root2 failed: %d %s", resp.StatusCode, raw)
	}
	root2ID := int64(decodeMap(t, raw)["id"].(float64))

	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/items/%d/reorganize", itemID), map[string]any{
		"mode":            "move",
		"target_root_dir": "/NewLibrary",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cross-root reorganize failed: %d %s", resp.StatusCode, raw)
	}
	orgRes := decodeMap(t, raw)
	if int64(orgRes["new_root_id"].(float64)) != root2ID || !strings.HasPrefix(orgRes["new_dir"].(string), "/NewLibrary/") {
		t.Fatalf("unexpected reorganize response: %v", orgRes)
	}

	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/roots/%d/scan", root1ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rescan root1 failed: %d %s", resp.StatusCode, raw)
	}
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/roots/%d/scan", root2ID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rescan root2 failed: %d %s", resp.StatusCode, raw)
	}

	resp, raw = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d", itemID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET item after cross-root rescan failed: %d %s", resp.StatusCode, raw)
	}
	itemObj := decodeMap(t, raw)["item"].(map[string]any)
	if int64(itemObj["root_id"].(float64)) != root2ID || int(itemObj["user_rating"].(float64)) != 9 {
		t.Fatalf("expected item preserved under root2 with rating=9, got %v", itemObj)
	}
}

type apiBlockingScraperProvider struct {
	started chan struct{}
	release chan struct{}
}

func (p *apiBlockingScraperProvider) Name() string { return "FANZA" }
func (p *apiBlockingScraperProvider) Search(_ context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	num := q.Number
	if num == "" {
		num = q.Identity.Canonical
	}
	return []metadata.SearchCandidate{{ID: num, Number: num, Title: "Blocked " + num, Provider: "FANZA", Score: 100}}, nil
}
func (p *apiBlockingScraperProvider) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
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
	return &metadata.Movie{ID: id, Number: id, Title: "Movie " + id, Provider: "FANZA"}, nil
}

func TestMediaLibraryV207SecurityCropFilterAndBackfillAsync(t *testing.T) {
	ctx := context.Background()
	localRoot := t.TempDir()
	strmRoot := t.TempDir()
	for _, num := range []string{"SSIS-001", "SSIS-002", "SSIS-003"} {
		dir := filepath.Join(localRoot, num)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, num+".mp4"), []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	extraDir := filepath.Join(strmRoot, "SSIS-001", "extrafanart")
	if err := os.MkdirAll(extraDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extraDir, "evil.html"), []byte("<html><script>alert(1)</script></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extraDir, "extrafanart-1.jpg"), makeTestJPEGBytes(t, 120, 80), 0o644); err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	database, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	blockingProv := &apiBlockingScraperProvider{started: started, release: release}
	scraperFactory := func(cfg config.AppConfig) (*scraper.Engine, error) {
		se, err := scraper.New(scraper.Config{TimeoutSec: 5, ProviderPriority: []string{"FANZA"}})
		if err != nil {
			return nil, err
		}
		se.Register(blockingProv)
		return se, nil
	}

	eng := engine.New(database, engine.NewHub(),
		engine.WithScraperFactory(scraperFactory),
		engine.WithOpDelayOverride(0, 0),
	)
	libSvc := library.New(database, eng.CoverService(), storage.NewClientFromConfig, library.Options{
		DataDir:        dataDir,
		ScraperFactory: scraperFactory,
	})
	srv, err := NewServer(database, eng, WithInitialPassword("secret"), WithLibraryService(libSvc), WithScraperFactory(scraperFactory))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(srv.Close)
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	env := &testEnv{db: database, srv: srv, httpTS: ts, client: &http.Client{Jar: jar, Timeout: 5 * time.Second}}
	env.login(t, "secret")

	configureStorage(t, env, map[string]any{
		"backend":    "local",
		"local_root": localRoot,
		"engine":     map[string]any{"op_delay_min_sec": 0, "op_delay_max_sec": 0},
		"cover":      map[string]any{"mode": "local_strm", "local_strm_root": strmRoot},
		"artwork":    map[string]any{"enabled": true, "mode": "cloud"},
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/api/media/roots", map[string]any{
		"name": "Lib", "category_id": "jav", "backend": "local", "root_kind": "library", "root_path": localRoot,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create root: %d %s", resp.StatusCode, raw)
	}
	rootID := int64(decodeMap(t, raw)["id"].(float64))
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/roots/%d/scan", rootID), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scan root: %d %s", resp.StatusCode, raw)
	}

	items, _, err := database.QueryMediaItems(ctx, db.MediaFilter{RootID: rootID, Page: 1, PageSize: 10})
	if err != nil || len(items) != 3 {
		t.Fatalf("QueryMediaItems: len=%d err=%v", len(items), err)
	}
	byNum := map[string]int64{}
	for _, it := range items {
		byNum[it.Number] = it.ID
	}
	id1 := byNum["SSIS-001"]

	// Set ratings: SSIS-001 -> 3, SSIS-002 -> 4, SSIS-003 -> 5
	for num, rating := range map[string]int{"SSIS-001": 3, "SSIS-002": 4, "SSIS-003": 5} {
		resp, raw = env.doJSON(t, http.MethodPatch, fmt.Sprintf("/api/media/items/%d", byNum[num]), map[string]any{"user_rating": rating})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("patch rating %s: %d %s", num, resp.StatusCode, raw)
		}
	}

	// 1. min_rating=4 SQL pagination
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/items?min_rating=4&page=1&page_size=1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list min_rating: %d %s", resp.StatusCode, raw)
	}
	m1 := decodeMap(t, raw)
	if int(m1["total"].(float64)) != 2 || len(m1["items"].([]any)) != 1 {
		t.Fatalf("expected total=2 len=1 for min_rating=4 page 1, got %s", raw)
	}
	resp, raw = env.doJSON(t, http.MethodGet, "/api/media/items?min_rating=4&page=2&page_size=1", nil)
	if resp.StatusCode != http.StatusOK || len(decodeMap(t, raw)["items"].([]any)) != 1 {
		t.Fatalf("expected 1 item on min_rating=4 page 2, got %d %s", resp.StatusCode, raw)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/api/media/items?min_rating=bad", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid min_rating, got %d", resp.StatusCode)
	}

	// 2. Artwork security headers, XSS attachment & traversal rejection
	resp, _ = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/artwork/..%%2F..%%2Fsecret", id1), nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for traversal artwork kind, got %d", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/artwork/extrafanart%%2Fevil.html", id1), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with safe octet-stream for extrafanart/evil.html, got %d", resp.StatusCode)
	}
	if resp.Header.Get("Content-Type") != "application/octet-stream" ||
		resp.Header.Get("Content-Disposition") != "attachment" ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		resp.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("unexpected security headers for html payload: %+v", resp.Header)
	}
	resp, _ = env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/artwork/extrafanart%%2Fextrafanart-1.jpg", id1), nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/jpeg" ||
		resp.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected headers for valid extrafanart jpeg: status=%d hdr=%+v", resp.StatusCode, resp.Header)
	}

	// 3. Crop artwork with explicit source="fanart"
	makeSolidJPEG := func(w, h int, c color.RGBA) []byte {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				img.Set(x, y, c)
			}
		}
		var b bytes.Buffer
		_ = jpeg.Encode(&b, img, &jpeg.Options{Quality: 90})
		return b.Bytes()
	}
	if _, err := libSvc.UploadArtwork(ctx, id1, "poster", makeSolidJPEG(600, 900, color.RGBA{R: 230, G: 10, B: 10, A: 255})); err != nil {
		t.Fatal(err)
	}
	if _, err := libSvc.UploadArtwork(ctx, id1, "fanart", makeSolidJPEG(1200, 800, color.RGBA{R: 10, G: 20, B: 230, A: 255})); err != nil {
		t.Fatal(err)
	}
	resp, raw = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/items/%d/artwork/crop", id1), map[string]any{
		"x": 50, "y": 50, "w": 300, "h": 450, "source": "fanart",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("crop source=fanart: %d %s", resp.StatusCode, raw)
	}
	resp, gotCropped := env.doJSON(t, http.MethodGet, fmt.Sprintf("/api/media/items/%d/artwork/poster", id1), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get cropped poster: %d", resp.StatusCode)
	}
	decImg, err := jpeg.Decode(bytes.NewReader(gotCropped))
	if err != nil {
		t.Fatal(err)
	}
	rC, _, bC, _ := decImg.At(decImg.Bounds().Dx()/2, decImg.Bounds().Dy()/2).RGBA()
	if bC>>8 < 180 || rC>>8 > 80 {
		t.Fatalf("expected blue cropped poster from fanart, got R=%d B=%d", rC>>8, bC>>8)
	}
	resp, _ = env.doJSON(t, http.MethodPost, fmt.Sprintf("/api/media/items/%d/artwork/crop", id1), map[string]any{
		"x": 0, "y": 0, "w": 100, "h": 100, "source": "invalid",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid crop source, got %d", resp.StatusCode)
	}

	// 4. Async backfill returns 202 with progress.running == true, and concurrent call returns 409 Conflict
	resp, raw = env.doJSON(t, http.MethodPost, "/api/media/backfill/run", map[string]any{
		"async":    true,
		"item_ids": []int64{id1},
		"kinds":    []string{"thumb"},
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("async backfill expected 202, got %d %s", resp.StatusCode, raw)
	}
	progMap := decodeMap(t, raw)["progress"].(map[string]any)
	if running, ok := progMap["running"].(bool); !ok || !running {
		t.Fatalf("expected progress.running=true synchronously on 202, got %s", raw)
	}
	resp2, raw2 := env.doJSON(t, http.MethodPost, "/api/media/backfill/run", map[string]any{
		"async":    true,
		"item_ids": []int64{id1},
		"kinds":    []string{"thumb"},
	})
	if resp2.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on concurrent async backfill, got %d %s", resp2.StatusCode, raw2)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for async backfill")
	}
	close(release)
}
