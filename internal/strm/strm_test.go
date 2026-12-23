package strm

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type mockEntry struct {
	entry    storage.Entry
	pickCode string
}

type mockCloudStorage struct {
	backend      string
	dirs         map[string][]mockEntry
	dirPaths     map[string]string
	fileBytes    map[string][]byte
	listErrByID  map[string]error
	resolveErrBy map[string]error
}

func newMockCloudStorage(backend string) *mockCloudStorage {
	return &mockCloudStorage{
		backend:      backend,
		dirs:         make(map[string][]mockEntry),
		dirPaths:     make(map[string]string),
		fileBytes:    make(map[string][]byte),
		listErrByID:  make(map[string]error),
		resolveErrBy: make(map[string]error),
	}
}

func (m *mockCloudStorage) BackendName() string { return m.backend }
func (m *mockCloudStorage) TestConnection(context.Context) error {
	return nil
}
func (m *mockCloudStorage) ResolveDir(_ context.Context, ref string) (string, error) {
	if err, ok := m.resolveErrBy[ref]; ok {
		return "", err
	}
	if id, ok := m.dirPaths[ref]; ok {
		return id, nil
	}
	if _, ok := m.dirs[ref]; ok {
		return ref, nil
	}
	return "", os.ErrNotExist
}
func (m *mockCloudStorage) ListDir(_ context.Context, dirID string) ([]storage.Entry, error) {
	if err, ok := m.listErrByID[dirID]; ok {
		return nil, err
	}
	items := m.dirs[dirID]
	out := make([]storage.Entry, len(items))
	for i, it := range items {
		out[i] = it.entry
	}
	return out, nil
}
func (m *mockCloudStorage) Mkdir(context.Context, string, string, *storage.Pacer) (string, error) {
	return "", errors.New("unsupported")
}
func (m *mockCloudStorage) Rename(context.Context, string, string, *storage.Pacer) error {
	return errors.New("unsupported")
}
func (m *mockCloudStorage) Move(context.Context, string, string, *storage.Pacer) error {
	return errors.New("unsupported")
}
func (m *mockCloudStorage) Delete(context.Context, []string, *storage.Pacer, string) error {
	return errors.New("unsupported")
}
func (m *mockCloudStorage) GetDownloadSource(context.Context, string, storage.DownloadOptions) (*storage.DownloadSource, error) {
	return nil, errors.New("unsupported")
}
func (m *mockCloudStorage) DownloadBytes(_ context.Context, fileID string, maxBytes int64, _ storage.DownloadOptions) ([]byte, error) {
	data, ok := m.fileBytes[fileID]
	if !ok {
		return nil, os.ErrNotExist
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, errors.New("file too large")
	}
	return slices.Clone(data), nil
}

type mockIndexProvider struct {
	items []IndexItemRecord
	err   error
}

func (p *mockIndexProvider) ListIndexItems(context.Context) ([]IndexItemRecord, error) {
	if p.err != nil {
		return nil, p.err
	}
	return p.items, nil
}

func testStrmBaseConfig(outputRoot string) config.AppConfig {
	cfg := config.DefaultConfig()
	cfg.Backend = config.BackendCD2
	cfg.Categories = []config.CategoryConfig{
		{
			ID:         "jav",
			Name:       "日区",
			Enabled:    true,
			Pipeline:   config.PipelineScrape,
			LibraryDir: "/library/jav",
		},
		{
			ID:         "cn",
			Name:       "国产",
			Enabled:    true,
			Pipeline:   config.PipelineClean,
			LibraryDir: "/library/国产精选",
		},
	}
	cfg.Strm.Enabled = true
	cfg.Strm.OutputRoot = outputRoot
	cfg.Strm.PlaybackBaseURL = "http://127.0.0.1:8088"
	cfg.Strm.SignSecret = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	cfg.Engine.MinVideoMB = 50
	cfg.Normalize()
	return cfg
}

func TestResolveOutputRootAndSafeJoin(t *testing.T) {
	base := t.TempDir()
	strmRoot := filepath.Join(base, "strm")
	localRoot := filepath.Join(base, "local")
	mountRoot := filepath.Join(base, "mount")

	cfg := config.DefaultConfig()
	if _, err := ResolveOutputRoot(cfg); err == nil {
		t.Fatal("expected error when no output root is configured")
	}

	// Fallback to Cover.LocalStrmRoot.
	cfg.Cover.LocalStrmRoot = strmRoot
	resolved, err := ResolveOutputRoot(cfg)
	if err != nil {
		t.Fatalf("ResolveOutputRoot fallback failed: %v", err)
	}
	if resolved != filepath.Clean(strmRoot) {
		t.Fatalf("expected %q, got %q", strmRoot, resolved)
	}

	// Overlap/nesting with LocalRoot must be rejected.
	for _, bad := range []string{
		localRoot,
		filepath.Join(localRoot, "sub"),
		filepath.Dir(localRoot),
	} {
		cfg2 := config.DefaultConfig()
		cfg2.LocalRoot = localRoot
		cfg2.Strm.OutputRoot = bad
		if _, err := ResolveOutputRoot(cfg2); err == nil {
			t.Fatalf("expected overlap error for output=%q local_root=%q", bad, localRoot)
		}
	}

	// Overlap/nesting with LocalMountPrefix must be rejected.
	for _, bad := range []string{
		mountRoot,
		filepath.Join(mountRoot, "strm"),
		filepath.Dir(mountRoot),
	} {
		cfg2 := config.DefaultConfig()
		cfg2.Cover.LocalMountPrefix = mountRoot
		cfg2.Strm.OutputRoot = bad
		if _, err := ResolveOutputRoot(cfg2); err == nil {
			t.Fatalf("expected overlap error for output=%q mount=%q", bad, mountRoot)
		}
	}

	// SafeJoinUnderRoot traversal checks.
	for _, badRel := range []string{
		"",
		".",
		"..",
		"../escape",
		"a/../../escape",
		"/etc/passwd",
		`\windows\system32`,
		`C:\escape`,
		`C:escape`,
		"a/b:c",
	} {
		if _, err := SafeJoinUnderRoot(strmRoot, badRel); err == nil {
			t.Fatalf("expected SafeJoinUnderRoot to reject %q", badRel)
		}
	}

	okPath, err := SafeJoinUnderRoot(strmRoot, "jav/三上悠亚/SSIS-001/SSIS-001.strm")
	if err != nil {
		t.Fatalf("SafeJoinUnderRoot valid path failed: %v", err)
	}
	want := filepath.Join(strmRoot, "jav", "三上悠亚", "SSIS-001", "SSIS-001.strm")
	if okPath != want {
		t.Fatalf("expected %q, got %q", want, okPath)
	}

	if got := StrmFileNameForVideo("SSIS-001.4K.mkv"); got != "SSIS-001.4K.strm" {
		t.Fatalf("unexpected StrmFileNameForVideo: %q", got)
	}
	if got := StrmFileNameForVideo("noext"); got != "noext.strm" {
		t.Fatalf("unexpected StrmFileNameForVideo without ext: %q", got)
	}
}

func TestLayoutModes(t *testing.T) {
	outRoot := filepath.Join(t.TempDir(), "strm")
	cfg := testStrmBaseConfig(outRoot)
	cfg.Categories = append(cfg.Categories, config.CategoryConfig{
		ID:       "custom_cat",
		Name:     "自定义分类",
		Enabled:  true,
		Pipeline: config.PipelineClean,
	})

	// 1. preserve_category
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	rel, err := ResolveCategoryRelDir(cfg, "jav", "/library/jav/三上悠亚/SSIS-001", "三上悠亚/SSIS-001")
	if err != nil || rel != "jav/三上悠亚/SSIS-001" {
		t.Fatalf("preserve_category jav failed: rel=%q err=%v", rel, err)
	}
	// Avoid double-prefix if relDir already starts with category subdir.
	rel2, err := ResolveCategoryRelDir(cfg, "jav", "", "jav/三上悠亚/SSIS-001")
	if err != nil || rel2 != "jav/三上悠亚/SSIS-001" {
		t.Fatalf("preserve_category already prefixed failed: rel=%q err=%v", rel2, err)
	}
	// Do NOT treat "jav_actress" as already prefixed by "jav".
	rel3, err := ResolveCategoryRelDir(cfg, "jav", "", "jav_actress/Work")
	if err != nil || rel3 != "jav/jav_actress/Work" {
		t.Fatalf("preserve_category segment prefix collision failed: rel=%q err=%v", rel3, err)
	}
	// Fallback to category Name when LibraryDir is empty, and categoryID when unknown.
	relName, err := ResolveCategoryRelDir(cfg, "custom_cat", "", "Actor/Movie")
	if err != nil || relName != "自定义分类/Actor/Movie" {
		t.Fatalf("preserve_category name fallback failed: rel=%q err=%v", relName, err)
	}
	relID, err := ResolveCategoryRelDir(cfg, "unlisted_id", "", "Actor/Movie")
	if err != nil || relID != "unlisted_id/Actor/Movie" {
		t.Fatalf("preserve_category ID fallback failed: rel=%q err=%v", relID, err)
	}

	// 2. flat_legacy
	cfg.Strm.LayoutMode = config.StrmLayoutFlatLegacy
	flatRel, err := ResolveCategoryRelDir(cfg, "jav", "/library/jav/三上悠亚/SSIS-001", "三上悠亚/SSIS-001")
	if err != nil || flatRel != "三上悠亚/SSIS-001" {
		t.Fatalf("flat_legacy failed: rel=%q err=%v", flatRel, err)
	}
	flatDerived, err := ResolveCategoryRelDir(cfg, "jav", "/library/jav/三上悠亚/SSIS-001", "")
	if err != nil || flatDerived != "三上悠亚/SSIS-001" {
		t.Fatalf("flat_legacy derived suffix failed: rel=%q err=%v", flatDerived, err)
	}

	// 3. prefix_map (longest-prefix wins, handles suffix containing relDir or empty suffix, and fallback).
	cfg.Strm.LayoutMode = config.StrmLayoutPrefixMap
	cfg.Strm.PrefixRules = []config.StrmPrefixRule{
		{CloudPrefix: "/library", LocalSubdir: "all_lib"},
		{CloudPrefix: "/library/jav", LocalSubdir: "mapped_jav"},
	}
	pm1, err := ResolveCategoryRelDir(cfg, "jav", "/library/jav/三上悠亚/SSIS-001", "三上悠亚/SSIS-001")
	if err != nil || pm1 != "mapped_jav/三上悠亚/SSIS-001" {
		t.Fatalf("prefix_map longest-prefix failed: rel=%q err=%v", pm1, err)
	}
	pm2, err := ResolveCategoryRelDir(cfg, "jav", "/library/jav", "三上悠亚/SSIS-001")
	if err != nil || pm2 != "mapped_jav/三上悠亚/SSIS-001" {
		t.Fatalf("prefix_map empty-suffix + relDir failed: rel=%q err=%v", pm2, err)
	}
	pmFallback, err := ResolveCategoryRelDir(cfg, "cn", "/other_cloud/国产/Video1", "Video1")
	if err != nil || pmFallback != "国产精选/Video1" {
		t.Fatalf("prefix_map unmatched fallback to preserve_category failed: rel=%q err=%v", pmFallback, err)
	}
}

func TestResolveCategoryRelDirAuthoritativeCloudTarget(t *testing.T) {
	outRoot := filepath.Join(t.TempDir(), "strm")
	cfg := testStrmBaseConfig(outRoot)
	cfg.Categories = []config.CategoryConfig{
		{
			ID:         "jav",
			Name:       "日区",
			Enabled:    true,
			Pipeline:   config.PipelineScrape,
			LibraryDir: "/115open/kurakeep/media/日区",
		},
		{
			ID:         "cn",
			Name:       "国产",
			Enabled:    true,
			Pipeline:   config.PipelineClean,
			LibraryDir: "/115open/kurakeep/media/国产",
		},
	}

	cloudDir := "/115open/kurakeep/media/日区/葵つかさ/SSIS-352 标题"

	// 1. preserve_category: truncated relDir (path.Base when root_id=0 or sub-root) must NOT drop actress dir.
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	got, err := ResolveCategoryRelDir(cfg, "jav", cloudDir, "SSIS-352 标题")
	if err != nil || got != "日区/葵つかさ/SSIS-352 标题" {
		t.Fatalf("preserve_category truncated relDir: got %q err=%v", got, err)
	}
	// Ancestor-prefixed relDir (when LibraryRoot is /115open/kurakeep) must NOT double-nest media/日区.
	got, err = ResolveCategoryRelDir(cfg, "jav", cloudDir, "media/日区/葵つかさ/SSIS-352 标题")
	if err != nil || got != "日区/葵つかさ/SSIS-352 标题" {
		t.Fatalf("preserve_category ancestor relDir: got %q err=%v", got, err)
	}
	// Leading-slash mismatch on LibraryDir still resolves cleanly.
	cfgNoSlash := cfg
	cfgNoSlash.Categories = []config.CategoryConfig{
		{ID: "jav", Name: "日区", Enabled: true, LibraryDir: "115open/kurakeep/media/日区"},
	}
	got, err = ResolveCategoryRelDir(cfgNoSlash, "jav", cloudDir, "SSIS-352 标题")
	if err != nil || got != "日区/葵つかさ/SSIS-352 标题" {
		t.Fatalf("preserve_category leading slash mismatch: got %q err=%v", got, err)
	}

	// 2. flat_legacy: authoritative cloudTargetDir suffix overrides truncated or over-prefixed relDir.
	cfg.Strm.LayoutMode = config.StrmLayoutFlatLegacy
	got, err = ResolveCategoryRelDir(cfg, "jav", cloudDir, "SSIS-352 标题")
	if err != nil || got != "葵つかさ/SSIS-352 标题" {
		t.Fatalf("flat_legacy truncated relDir: got %q err=%v", got, err)
	}
	got, err = ResolveCategoryRelDir(cfg, "jav", cloudDir, "日区/葵つかさ/SSIS-352 标题")
	if err != nil || got != "葵つかさ/SSIS-352 标题" {
		t.Fatalf("flat_legacy over-prefixed relDir: got %q err=%v", got, err)
	}

	// 3. prefix_map: over-prefixed relDir must NOT double-append cleanSuffix + "/" + normRel.
	cfg.Strm.LayoutMode = config.StrmLayoutPrefixMap
	cfg.Strm.PrefixRules = []config.StrmPrefixRule{
		{CloudPrefix: "/115open/kurakeep/media/日区", LocalSubdir: "日区"},
	}
	got, err = ResolveCategoryRelDir(cfg, "jav", cloudDir, "日区/葵つかさ/SSIS-352 标题")
	if err != nil || got != "日区/葵つかさ/SSIS-352 标题" {
		t.Fatalf("prefix_map over-prefixed relDir doubled: got %q err=%v", got, err)
	}
	got, err = ResolveCategoryRelDir(cfg, "jav", cloudDir, "SSIS-352 标题")
	if err != nil || got != "日区/葵つかさ/SSIS-352 标题" {
		t.Fatalf("prefix_map truncated relDir: got %q err=%v", got, err)
	}

	// 4. ResolveCloudTargetRelDir: ExtraSyncDirs longest-prefix wins over shorter category LibraryDir.
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	cfg.Strm.ExtraSyncDirs = []config.StrmExtraSyncDir{
		{
			ID:          "extra-vip",
			Enabled:     true,
			CloudDir:    "/115open/kurakeep/media/日区/精选合集",
			LocalSubdir: "VIP精选",
		},
	}
	gotExtra, err := ResolveCloudTargetRelDir(cfg, "jav", "/115open/kurakeep/media/日区/精选合集/葵つかさ/SSIS-352 标题", "SSIS-352 标题")
	if err != nil || gotExtra != "VIP精选/葵つかさ/SSIS-352 标题" {
		t.Fatalf("ResolveCloudTargetRelDir extra sync dir failed: got %q err=%v", gotExtra, err)
	}
	gotCat, err := ResolveCloudTargetRelDir(cfg, "jav", cloudDir, "SSIS-352 标题")
	if err != nil || gotCat != "日区/葵つかさ/SSIS-352 标题" {
		t.Fatalf("ResolveCloudTargetRelDir category fallback failed: got %q err=%v", gotCat, err)
	}
}

func TestBuildStrmContentAndSigning(t *testing.T) {
	sec1, err := GenerateSignSecret()
	if err != nil || len(sec1) != 64 {
		t.Fatalf("GenerateSignSecret failed: len=%d err=%v", len(sec1), err)
	}
	sec2, err := GenerateSignSecret()
	if err != nil || sec1 == sec2 {
		t.Fatalf("expected distinct random secrets")
	}

	outRoot := filepath.Join(t.TempDir(), "strm")
	cfg := testStrmBaseConfig(outRoot)

	// 1. kurakeep_302 with 115 PickCode + spaces & special chars + URLEncode=false (keeps CJK, encodes spaces/%?&+=#)
	cfg.Strm.URLEncode = false
	fileName := "测试 视频 100%?&=+#.mp4"
	content115, err := BuildStrmContent(cfg, ContentInput{
		Backend:       config.Backend115,
		CloudFilePath: "/library/cn/" + fileName,
		FileID:        "998877",
		PickCode:      "pickabc123",
		FileName:      fileName,
	})
	if err != nil {
		t.Fatalf("BuildStrmContent 115 failed: %v", err)
	}
	if strings.Contains(content115, "+.mp4") || !strings.Contains(content115, "%20") {
		t.Fatalf("expected space encoded as %%20 (not +), got %q", content115)
	}
	if !strings.Contains(content115, "测试%20视频%20100%25%3F%26%3D%2B%23.mp4") {
		t.Fatalf("unexpected encoded filename segment in %q", content115)
	}
	u, err := url.Parse(content115)
	if err != nil {
		t.Fatalf("invalid generated URL %q: %v", content115, err)
	}
	sig := u.Query().Get("sig")
	if !VerifySignature(cfg.Strm.SignSecret, config.Backend115, "pickabc123", fileName, sig) {
		t.Fatalf("signature verification failed for %q", content115)
	}
	if VerifySignature(cfg.Strm.SignSecret, config.Backend115, "pickabc123", "tampered.mp4", sig) {
		t.Fatal("expected tampered filename to fail signature verification")
	}
	if VerifySignature("", config.Backend115, "pickabc123", fileName, sig) {
		t.Fatal("expected empty secret to fail signature verification")
	}

	// 2. 115 fallback to fid: when PickCode is empty + URLEncode=true
	cfg.Strm.URLEncode = true
	contentFid, err := BuildStrmContent(cfg, ContentInput{
		Backend:  config.Backend115,
		FileID:   "776655",
		FileName: "测试.mkv",
	})
	if err != nil {
		t.Fatalf("BuildStrmContent 115 fid fallback failed: %v", err)
	}
	if !strings.Contains(contentFid, "/strm/play/115/fid:776655/%E6%B5%8B%E8%AF%95.mkv?sig=") {
		t.Fatalf("unexpected fid URL: %q", contentFid)
	}
	uFid, err := url.Parse(contentFid)
	if err != nil {
		t.Fatalf("parse fid URL failed: %v", err)
	}
	if !VerifySignature(cfg.Strm.SignSecret, config.Backend115, "fid:776655", "测试.mkv", uFid.Query().Get("sig")) {
		t.Fatalf("signature verify failed for fid URL %q", contentFid)
	}
	pc, fid, err := DecodePlaybackRef115(EncodePlaybackRef115("", "776655"))
	if err != nil || pc != "" || fid != "776655" {
		t.Fatalf("DecodePlaybackRef115 fid round-trip failed: pc=%q fid=%q err=%v", pc, fid, err)
	}

	// 3. CD2 base64 RawURLEncoding round-trip
	cd2CloudPath := "/library/jav/三上悠亚/SSIS-001/SSIS-001.mp4"
	contentCD2, err := BuildStrmContent(cfg, ContentInput{
		Backend:       config.BackendCD2,
		CloudFilePath: cd2CloudPath,
		FileName:      "SSIS-001.mp4",
	})
	if err != nil {
		t.Fatalf("BuildStrmContent CD2 failed: %v", err)
	}
	cd2Ref := EncodePlaybackRefCD2(cd2CloudPath)
	if !strings.Contains(contentCD2, "/strm/play/cd2/"+cd2Ref+"/SSIS-001.mp4?sig=") {
		t.Fatalf("unexpected CD2 URL: %q", contentCD2)
	}
	decodedCD2, err := DecodePlaybackRefCD2(cd2Ref)
	if err != nil || decodedCD2 != cd2CloudPath {
		t.Fatalf("DecodePlaybackRefCD2 failed: %q err=%v", decodedCD2, err)
	}

	// 4. Empty SignSecret error in kurakeep_302
	cfgNoSecret := cfg
	cfgNoSecret.Strm.SignSecret = ""
	if _, err := BuildStrmContent(cfgNoSecret, ContentInput{
		Backend:       config.BackendCD2,
		CloudFilePath: cd2CloudPath,
		FileName:      "SSIS-001.mp4",
	}); err == nil {
		t.Fatal("expected error when SignSecret is empty in kurakeep_302 mode")
	}

	// 5. path_replace: PrefixRules.ContentPrefix wins over PathReplaceFrom/PathReplaceTo
	cfgPR := cfg
	cfgPR.Strm.ContentMode = config.StrmContentPathReplace
	cfgPR.Strm.PathReplaceFrom = "/library"
	cfgPR.Strm.PathReplaceTo = `Z:\CloudDrive`
	cfgPR.Strm.PrefixRules = []config.StrmPrefixRule{
		{CloudPrefix: "/library/jav", LocalSubdir: "jav", ContentPrefix: "/mnt/cd2/jav"},
	}
	pr1, err := BuildStrmContent(cfgPR, ContentInput{
		CloudFilePath: "/library/jav/三上悠亚/SSIS-001.mp4",
		FileName:      "SSIS-001.mp4",
	})
	if err != nil || pr1 != "/mnt/cd2/jav/三上悠亚/SSIS-001.mp4" {
		t.Fatalf("path_replace ContentPrefix rule failed: %q err=%v", pr1, err)
	}
	pr2, err := BuildStrmContent(cfgPR, ContentInput{
		CloudFilePath: "/library/cn/Demo/Video.mp4",
		FileName:      "Video.mp4",
	})
	if err != nil || pr2 != `Z:\CloudDrive\cn\Demo\Video.mp4` {
		t.Fatalf("path_replace PathReplaceFrom/To failed: %q err=%v", pr2, err)
	}

	// 6. url_prefix
	cfgUP := cfg
	cfgUP.Strm.ContentMode = config.StrmContentURLPrefix
	cfgUP.Strm.URLPrefix = "https://alist.example.com/d"
	cfgUP.Strm.URLStripPrefix = "/library"
	cfgUP.Strm.URLEncode = true
	up1, err := BuildStrmContent(cfgUP, ContentInput{
		CloudFilePath: "/library/jav/Actor One/SSIS 001.mp4",
		FileName:      "SSIS 001.mp4",
	})
	if err != nil || up1 != "https://alist.example.com/d/jav/Actor%20One/SSIS%20001.mp4" {
		t.Fatalf("url_prefix failed: %q err=%v", up1, err)
	}
}

func TestWriterIdempotencyCollisionsAndSubtitles(t *testing.T) {
	ctx := context.Background()
	outRoot := filepath.Join(t.TempDir(), "strm")
	target := filepath.Join(outRoot, "jav", "SSIS-001", "SSIS-001.strm")
	remoteMtime := int64(1700000000)

	var artifactCalls int
	onArt := func(root, p string, data []byte) {
		artifactCalls++
	}

	// DryRun creates nothing and fires no artifact callback.
	dryRes, err := WriteStrmFile(ctx, outRoot, target, "http://a/1.mp4", remoteMtime, true, onArt)
	if err != nil || dryRes.Action != ActionCreated || artifactCalls != 0 {
		t.Fatalf("unexpected dryRun write result: %+v calls=%d err=%v", dryRes, artifactCalls, err)
	}
	if _, statErr := os.Stat(target); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("dryRun unexpectedly wrote target file")
	}

	// Real create writes file and aligns mtime.
	res1, err := WriteStrmFile(ctx, outRoot, target, "http://a/1.mp4", remoteMtime, false, onArt)
	if err != nil || res1.Action != ActionCreated || artifactCalls != 1 {
		t.Fatalf("unexpected create write result: %+v calls=%d err=%v", res1, artifactCalls, err)
	}
	st1, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat written file: %v", err)
	}
	if st1.ModTime().Unix() != remoteMtime {
		t.Fatalf("expected mtime %d, got %d", remoteMtime, st1.ModTime().Unix())
	}

	// Modify local mtime manually, then rewrite identical content -> ActionUnchanged and mtime must NOT change!
	sentinelTime := time.Unix(1711111111, 0)
	if err := os.Chtimes(target, sentinelTime, sentinelTime); err != nil {
		t.Fatalf("chtimes sentinel: %v", err)
	}
	res2, err := WriteStrmFile(ctx, outRoot, target, "http://a/1.mp4", remoteMtime+100, false, onArt)
	if err != nil || res2.Action != ActionUnchanged || artifactCalls != 1 {
		t.Fatalf("expected unchanged write, got %+v calls=%d err=%v", res2, artifactCalls, err)
	}
	st2, _ := os.Stat(target)
	if !st2.ModTime().Equal(sentinelTime) {
		t.Fatalf("idempotent rewrite altered mtime: got %v want %v", st2.ModTime(), sentinelTime)
	}

	// Changed content -> ActionUpdated, mtime aligned, onArtifact NOT re-invoked.
	res3, err := WriteStrmFile(ctx, outRoot, target, "http://a/2.mp4", remoteMtime+200, false, onArt)
	if err != nil || res3.Action != ActionUpdated || artifactCalls != 1 {
		t.Fatalf("expected updated write, got %+v calls=%d err=%v", res3, artifactCalls, err)
	}
	st3, _ := os.Stat(target)
	if st3.ModTime().Unix() != remoteMtime+200 {
		t.Fatalf("expected updated mtime %d, got %d", remoteMtime+200, st3.ModTime().Unix())
	}

	// Collision resolution: Mtime newest > Size largest > FileName lexicographically smallest.
	localDir := filepath.Join(outRoot, "jav", "Work")
	winners, skipped := ResolveStrmCollisions([]VideoCandidate{
		{FileName: "movie.mkv", Size: 2 << 30, Mtime: 100, LocalDir: localDir},
		{FileName: "movie.mp4", Size: 1 << 30, Mtime: 200, LocalDir: localDir},
		{FileName: "other.avi", Size: 1 << 30, Mtime: 300, LocalDir: localDir},
		{FileName: "other.mp4", Size: 3 << 30, Mtime: 300, LocalDir: localDir},
	})
	if len(winners) != 2 || len(skipped) != 2 {
		t.Fatalf("unexpected collision result: winners=%d skipped=%d", len(winners), len(skipped))
	}
	if winners[0].FileName != "movie.mp4" || winners[1].FileName != "other.mp4" {
		t.Fatalf("unexpected collision winners: %+v", winners)
	}

	// Subtitle sync tests.
	mc := newMockCloudStorage(config.BackendCD2)
	mc.fileBytes["sub1"] = []byte("1\n00:00:01,000 --> 00:00:02,000\nhello\n")
	subDir := filepath.Join(outRoot, "jav", "SSIS-001")
	subRes, err := SyncSubtitleLocal(ctx, outRoot, subDir, "SSIS-001.zh.srt", "sub1", config.BackendCD2, int64(len(mc.fileBytes["sub1"])), 10, mc, storage.DownloadOptions{}, false, onArt)
	if err != nil || subRes.Action != ActionCreated {
		t.Fatalf("expected subtitle created, got %+v err=%v", subRes, err)
	}
	// Repeat with same size skips download (ActionUnchanged).
	delete(mc.fileBytes, "sub1")
	subRes2, err := SyncSubtitleLocal(ctx, outRoot, subDir, "SSIS-001.zh.srt", "sub1", config.BackendCD2, subRes.Bytes, 10, mc, storage.DownloadOptions{}, false, onArt)
	if err != nil || subRes2.Action != ActionUnchanged {
		t.Fatalf("expected subtitle unchanged on matching size, got %+v err=%v", subRes2, err)
	}
	// Oversized or unsupported extensions skipped cleanly.
	subBig, err := SyncSubtitleLocal(ctx, outRoot, subDir, "big.ass", "sub2", config.BackendCD2, 20<<20, 10, mc, storage.DownloadOptions{}, false, nil)
	if err != nil || subBig.Action != ActionSkipped {
		t.Fatalf("expected oversized subtitle skipped, got %+v err=%v", subBig, err)
	}
	subTxt, err := SyncSubtitleLocal(ctx, outRoot, subDir, "readme.txt", "sub3", config.BackendCD2, 100, 10, mc, storage.DownloadOptions{}, false, nil)
	if err != nil || subTxt.Action != ActionSkipped {
		t.Fatalf("expected non-subtitle skipped, got %+v err=%v", subTxt, err)
	}
}

func TestSyncFromIndex(t *testing.T) {
	outRoot := filepath.Join(t.TempDir(), "strm")
	cfg := testStrmBaseConfig(outRoot)
	cfg.Backend = config.Backend115

	svc := NewService()
	provider := &mockIndexProvider{
		items: []IndexItemRecord{
			{
				ItemID:         1,
				CategoryID:     "jav",
				CloudTargetDir: "/library/jav/三上悠亚/SSIS-001",
				RelDir:         "三上悠亚/SSIS-001",
				Backend:        config.Backend115,
				Videos: []SyncVideoInput{
					{FileID: "1001", PickCode: "pc1001", FileName: "SSIS-001.mkv", Size: 1 << 30, Mtime: 100},
					{FileID: "1002", PickCode: "pc1002", FileName: "SSIS-001.mp4", Size: 2 << 30, Mtime: 200},
				},
			},
			{
				ItemID:         2,
				CategoryID:     "cn",
				CloudTargetDir: "/library/国产精选/作品A",
				RelDir:         "作品A",
				Backend:        config.Backend115,
				Videos: []SyncVideoInput{
					{FileID: "2001", FileName: "作品A.mp4", Size: 1 << 30, Mtime: 150},
				},
			},
		},
	}

	res, err := svc.SyncFromIndex(context.Background(), cfg, provider, false)
	if err != nil {
		t.Fatalf("SyncFromIndex failed: %v", err)
	}
	if res.Stats.Created != 2 || res.Stats.SkippedCollisions != 1 {
		t.Fatalf("unexpected SyncFromIndex stats: %+v", res.Stats)
	}

	javStrm := filepath.Join(outRoot, "jav", "三上悠亚", "SSIS-001", "SSIS-001.strm")
	raw1, err := os.ReadFile(javStrm)
	if err != nil {
		t.Fatalf("missing generated jav strm: %v", err)
	}
	if !strings.Contains(string(raw1), "/strm/play/115/pc1002/SSIS-001.mp4?sig=") {
		t.Fatalf("expected winning mp4 pickcode in strm, got %q", string(raw1))
	}

	cnStrm := filepath.Join(outRoot, "国产精选", "作品A", "作品A.strm")
	raw2, err := os.ReadFile(cnStrm)
	if err != nil {
		t.Fatalf("missing generated cn strm: %v", err)
	}
	if !strings.Contains(string(raw2), "/strm/play/115/fid:2001/") {
		t.Fatalf("expected fid fallback in cn strm, got %q", string(raw2))
	}

	// Second run is completely unchanged.
	res2, err := svc.SyncFromIndex(context.Background(), cfg, provider, false)
	if err != nil || res2.Stats.Unchanged != 2 || res2.Stats.Created != 0 {
		t.Fatalf("expected second SyncFromIndex unchanged: %+v err=%v", res2, err)
	}
}

func TestSyncItemMultiPartAndSubtitle(t *testing.T) {
	ctx := context.Background()
	outRoot := filepath.Join(t.TempDir(), "strm")
	cfg := testStrmBaseConfig(outRoot)
	cfg.Strm.ContentMode = config.StrmContentKuraKeep302

	mc := newMockCloudStorage(config.BackendCD2)
	mc.fileBytes["sub-cd1"] = []byte("1\n00:00:01,000 --> 00:00:02,000\nline1\n")

	svc := NewService()
	res, err := svc.SyncItem(ctx, cfg, mc, SyncItemInput{
		CategoryID:     "jav",
		CloudTargetDir: "/library/jav/三上悠亚/SSIS-001",
		RelDir:         "三上悠亚/SSIS-001",
		Videos: []SyncVideoInput{
			{CloudFilePath: "/library/jav/三上悠亚/SSIS-001/SSIS-001-CD1.mp4", FileID: "/library/jav/三上悠亚/SSIS-001/SSIS-001-CD1.mp4", FileName: "SSIS-001-CD1.mp4", Size: 1 << 30, Mtime: 100},
			{CloudFilePath: "/library/jav/三上悠亚/SSIS-001/SSIS-001-CD2.mp4", FileID: "/library/jav/三上悠亚/SSIS-001/SSIS-001-CD2.mp4", FileName: "SSIS-001-CD2.mp4", Size: 1 << 30, Mtime: 100},
		},
		Subtitles: []SubtitleCandidate{
			{FileID: "sub-cd1", FileName: "SSIS-001-CD1.srt", Size: int64(len(mc.fileBytes["sub-cd1"]))},
		},
	}, false)
	if err != nil {
		t.Fatalf("SyncItem failed: %v", err)
	}
	if res.Stats.Created != 2 || res.Stats.SubtitlesCreated != 1 {
		t.Fatalf("unexpected SyncItem stats: %+v", res.Stats)
	}
	for _, f := range []string{"SSIS-001-CD1.strm", "SSIS-001-CD2.strm", "SSIS-001-CD1.srt"} {
		if _, err := os.Stat(filepath.Join(outRoot, "jav", "三上悠亚", "SSIS-001", f)); err != nil {
			t.Fatalf("expected %s to exist: %v", f, err)
		}
	}
}

func TestSyncFromStorageGuardrailsAndOrphanCleanup(t *testing.T) {
	ctx := context.Background()
	outRoot := filepath.Join(t.TempDir(), "strm")
	cfg := testStrmBaseConfig(outRoot)
	cfg.Strm.CleanOrphans = true
	cfg.Strm.ExcludeNames = []string{".kurakeep_recycle", "@eaDir", "#recycle", "SkipMe"}
	cfg.Strm.ExtraSyncDirs = []config.StrmExtraSyncDir{
		{ID: "extra4k", Name: "4K", CloudDir: "/extra/4k", LocalSubdir: "extra_4k", Enabled: true},
	}

	mc := newMockCloudStorage(config.BackendCD2)
	mc.dirs["/library/jav"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/jav/ActorA", Name: "ActorA", IsDir: true}},
		{entry: storage.Entry{ID: "/library/jav/.kurakeep_recycle", Name: ".kurakeep_recycle", IsDir: true}},
		{entry: storage.Entry{ID: "/library/jav/@EADIR", Name: "@EADIR", IsDir: true}},
		{entry: storage.Entry{ID: "/library/jav/skipme", Name: "skipme", IsDir: true}},
	}
	mc.dirs["/library/jav/ActorA"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/jav/ActorA/SSIS-001", Name: "SSIS-001", IsDir: true}},
	}
	mc.dirs["/library/jav/ActorA/SSIS-001"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/jav/ActorA/SSIS-001/SSIS-001.mp4", Name: "SSIS-001.mp4", Size: 200 << 20, Mtime: 500}},
		{entry: storage.Entry{ID: "/library/jav/ActorA/SSIS-001/trailer_small.mp4", Name: "trailer_small.mp4", Size: 5 << 20, Mtime: 500}},
		{entry: storage.Entry{ID: "/library/jav/ActorA/SSIS-001/SSIS-001.srt", Name: "SSIS-001.srt", Size: 12}},
	}
	mc.fileBytes["/library/jav/ActorA/SSIS-001/SSIS-001.srt"] = []byte("subtitle-srt")
	mc.dirs["/library/jav/.kurakeep_recycle"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/jav/.kurakeep_recycle/deleted.mp4", Name: "deleted.mp4", Size: 500 << 20}},
	}
	mc.dirs["/library/jav/@EADIR"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/jav/@EADIR/thumb.mp4", Name: "thumb.mp4", Size: 500 << 20}},
	}
	mc.dirs["/library/jav/skipme"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/jav/skipme/skip.mp4", Name: "skip.mp4", Size: 500 << 20}},
	}
	mc.dirs["/library/国产精选"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/国产精选/作品一", Name: "作品一", IsDir: true}},
	}
	mc.dirs["/library/国产精选/作品一"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/国产精选/作品一/作品一.mp4", Name: "作品一.mp4", Size: 100 << 20, Mtime: 600}},
	}
	mc.dirs["/extra/4k"] = []mockEntry{
		{entry: storage.Entry{ID: "/extra/4k/Sub", Name: "Sub", IsDir: true}},
	}
	mc.dirs["/extra/4k/Sub"] = []mockEntry{
		{entry: storage.Entry{ID: "/extra/4k/Sub/Demo.mkv", Name: "Demo.mkv", Size: 300 << 20, Mtime: 700}},
	}

	// Pre-populate orphans AND non-.strm files (real video, poster, nfo) inside the scan scope.
	orphanDir := filepath.Join(outRoot, "jav", "OldActor", "OLD-999")
	if err := os.MkdirAll(orphanDir, 0o755); err != nil {
		t.Fatal(err)
	}
	orphanStrm := filepath.Join(orphanDir, "OLD-999.strm")
	if err := os.WriteFile(orphanStrm, []byte("http://stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	protectedDir := filepath.Join(outRoot, "jav", "ActorA", "SSIS-001")
	if err := os.MkdirAll(protectedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realVideo := filepath.Join(protectedDir, "local_real.mp4")
	posterFile := filepath.Join(protectedDir, "poster.jpg")
	nfoFile := filepath.Join(protectedDir, "movie.nfo")
	extraOrphanStrm := filepath.Join(protectedDir, "stale.strm")
	for p, data := range map[string]string{
		realVideo:       "real-video-bytes",
		posterFile:      "poster-bytes",
		nfoFile:         "<movie/>",
		extraOrphanStrm: "http://stale-in-active-dir",
	} {
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	svc := NewService()

	// 1. Simulate a transient ListDir failure: CleanOrphans MUST BE SKIPPED!
	mc.listErrByID["/library/国产精选"] = errors.New("temporary cloud rate limit")
	incompleteRes, err := svc.SyncFromStorage(ctx, cfg, mc, nil, SyncStorageOptions{}, false)
	if err != nil {
		t.Fatalf("unexpected fatal error on partial scan failure: %v", err)
	}
	if !incompleteRes.Incomplete || incompleteRes.Stats.OrphansRemoved != 0 {
		t.Fatalf("expected Incomplete=true and OrphansRemoved=0, got %+v", incompleteRes)
	}
	if _, statErr := os.Stat(orphanStrm); statErr != nil {
		t.Fatalf("safety guardrail failed: orphan strm deleted during incomplete scan: %v", statErr)
	}

	// 1b. Simulate ctx cancellation during scan: CleanOrphans MUST BE SKIPPED!
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, cErr := svc.SyncFromStorage(canceledCtx, cfg, mc, nil, SyncStorageOptions{}, false); !errors.Is(cErr, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", cErr)
	}
	if _, statErr := os.Stat(orphanStrm); statErr != nil {
		t.Fatalf("safety guardrail failed on canceled ctx: orphan deleted: %v", statErr)
	}

	// 2. Fix error and run complete scan: orphan .strm files and empty dirs are removed,
	// while excluded dirs and small videos are skipped, and real videos/posters/NFOs are untouched!
	delete(mc.listErrByID, "/library/国产精选")
	res, err := svc.SyncFromStorage(ctx, cfg, mc, nil, SyncStorageOptions{}, false)
	if err != nil {
		t.Fatalf("SyncFromStorage complete run failed: %v", err)
	}
	if res.Incomplete {
		t.Fatalf("expected complete scan, warnings=%v", res.Warnings)
	}
	if res.Stats.TotalVideos != 3 || res.Stats.Created != 1 || res.Stats.Unchanged != 2 || res.Stats.OrphansRemoved != 2 || res.Stats.EmptyDirsRemoved != 2 {
		t.Fatalf("unexpected SyncFromStorage stats: %+v warnings=%v", res.Stats, res.Warnings)
	}
	if _, statErr := os.Stat(orphanStrm); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected orphan strm deleted, statErr=%v", statErr)
	}
	if _, statErr := os.Stat(extraOrphanStrm); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected stale.strm deleted, statErr=%v", statErr)
	}
	if _, statErr := os.Stat(orphanDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected empty orphanDir pruned, statErr=%v", statErr)
	}
	for _, preserved := range []string{
		realVideo,
		posterFile,
		nfoFile,
		filepath.Join(protectedDir, "SSIS-001.strm"),
		filepath.Join(protectedDir, "SSIS-001.srt"),
		filepath.Join(outRoot, "国产精选", "作品一", "作品一.strm"),
		filepath.Join(outRoot, "extra_4k", "Sub", "Demo.strm"),
	} {
		if _, statErr := os.Stat(preserved); statErr != nil {
			t.Fatalf("expected %q to exist, err=%v", preserved, statErr)
		}
	}
	// Small trailer & excluded directories must NOT generate .strm files.
	for _, absent := range []string{
		filepath.Join(protectedDir, "trailer_small.strm"),
		filepath.Join(outRoot, "jav", ".kurakeep_recycle", "deleted.strm"),
		filepath.Join(outRoot, "jav", "@EADIR", "thumb.strm"),
		filepath.Join(outRoot, "jav", "skipme", "skip.strm"),
	} {
		if _, statErr := os.Stat(absent); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected excluded/small %q not to exist", absent)
		}
	}

	// 3. Test EntryPickCodeFunc injection on 115 backend.
	cfg115 := testStrmBaseConfig(filepath.Join(t.TempDir(), "strm115"))
	cfg115.Backend = config.Backend115
	mc115 := newMockCloudStorage(config.Backend115)
	mc115.dirPaths["/library/jav"] = "cid_jav"
	mc115.dirs["cid_jav"] = []mockEntry{
		{entry: storage.Entry{ID: "9001", Name: "ABC-123.mp4", Size: 100 << 20}},
	}
	svc115 := &Service{
		EntryPickCode: func(e storage.Entry) string {
			if e.ID == "9001" {
				return "injected_pc_9001"
			}
			return ""
		},
	}
	res115, err := svc115.SyncFromStorage(ctx, cfg115, mc115, nil, SyncStorageOptions{CategoryID: "jav"}, false)
	if err != nil || res115.Stats.Created != 1 {
		t.Fatalf("115 EntryPickCodeFunc sync failed: %+v err=%v", res115, err)
	}
	strm115Raw, err := os.ReadFile(filepath.Join(cfg115.Strm.OutputRoot, "jav", "ABC-123.strm"))
	if err != nil || !strings.Contains(string(strm115Raw), "/strm/play/115/injected_pc_9001/ABC-123.mp4") {
		t.Fatalf("expected injected pickCode in 115 strm, got %q err=%v", string(strm115Raw), err)
	}
}

func TestRenameOrRewriteRemoveAndPreview(t *testing.T) {
	ctx := context.Background()
	outRoot := filepath.Join(t.TempDir(), "strm")
	cfg := testStrmBaseConfig(outRoot)
	svc := NewService()

	// Seed old item via SyncItem.
	_, err := svc.SyncItem(ctx, cfg, nil, SyncItemInput{
		CategoryID:     "jav",
		CloudTargetDir: "/library/jav/OldActor/OLD-001",
		RelDir:         "OldActor/OLD-001",
		Videos: []SyncVideoInput{
			{CloudFilePath: "/library/jav/OldActor/OLD-001/OLD-001.mp4", FileID: "/library/jav/OldActor/OLD-001/OLD-001.mp4", FileName: "OLD-001.mp4", Size: 100 << 20, Mtime: 100},
		},
	}, false)
	if err != nil {
		t.Fatalf("seed SyncItem failed: %v", err)
	}
	oldSub := filepath.Join(outRoot, "jav", "OldActor", "OLD-001", "OLD-001.srt")
	if err := os.WriteFile(oldSub, []byte("sub"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Rename/rewash into NewActor/NEW-001.
	renRes, err := svc.RenameOrRewriteItem(ctx, cfg, nil, RenameItemInput{
		CategoryID:    "jav",
		OldCloudDir:   "/library/jav/OldActor/OLD-001",
		OldRelDir:     "OldActor/OLD-001",
		NewCloudDir:   "/library/jav/NewActor/NEW-001",
		NewRelDir:     "NewActor/NEW-001",
		OldVideoNames: []string{"OLD-001.mp4"},
		NewVideos: []SyncVideoInput{
			{CloudFilePath: "/library/jav/NewActor/NEW-001/NEW-001.mp4", FileID: "/library/jav/NewActor/NEW-001/NEW-001.mp4", FileName: "NEW-001.mp4", Size: 100 << 20, Mtime: 200},
		},
		SubtitleRenames: []SubtitleRenamePair{
			{OldName: "OLD-001.srt", NewName: "NEW-001.srt"},
		},
	}, false)
	if err != nil {
		t.Fatalf("RenameOrRewriteItem failed: %v", err)
	}
	if renRes.Stats.Created != 1 || renRes.Stats.OrphansRemoved != 1 || renRes.Stats.SubtitlesUpdated != 1 || renRes.Stats.EmptyDirsRemoved == 0 {
		t.Fatalf("unexpected RenameOrRewriteItem stats: %+v", renRes.Stats)
	}
	if _, err := os.Stat(filepath.Join(outRoot, "jav", "NewActor", "NEW-001", "NEW-001.strm")); err != nil {
		t.Fatalf("expected new strm created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outRoot, "jav", "NewActor", "NEW-001", "NEW-001.srt")); err != nil {
		t.Fatalf("expected renamed subtitle: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outRoot, "jav", "OldActor", "OLD-001")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected old empty dir pruned, err=%v", err)
	}

	// RemoveStrmsForDir removes ONLY .strm files, keeping non-.strm files like poster.jpg.
	newDir := filepath.Join(outRoot, "jav", "NewActor", "NEW-001")
	keepPoster := filepath.Join(newDir, "poster.jpg")
	if err := os.WriteFile(keepPoster, []byte("jpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	rmRes, err := svc.RemoveStrmsForDir(cfg, "jav", "/library/jav/NewActor/NEW-001", "NewActor/NEW-001", false)
	if err != nil || rmRes.Stats.OrphansRemoved != 1 {
		t.Fatalf("unexpected RemoveStrmsForDir result: %+v err=%v", rmRes, err)
	}
	if _, err := os.Stat(filepath.Join(newDir, "NEW-001.strm")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected NEW-001.strm removed")
	}
	if _, err := os.Stat(keepPoster); err != nil {
		t.Fatalf("RemoveStrmsForDir must not delete poster.jpg: %v", err)
	}

	// Same-dir rename removes only OldVideoNames and leaves sibling movie .strm untouched.
	sameDir := filepath.Join(outRoot, "jav", "SharedActor")
	if err := os.MkdirAll(sameDir, 0o755); err != nil {
		t.Fatal(err)
	}
	siblingStrm := filepath.Join(sameDir, "SIB-001.strm")
	if err := os.WriteFile(siblingStrm, []byte("keep-sibling"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldInSame := filepath.Join(sameDir, "OLD-002.strm")
	if err := os.WriteFile(oldInSame, []byte("old-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	sameRes, err := svc.RenameOrRewriteItem(ctx, cfg, nil, RenameItemInput{
		CategoryID:    "jav",
		OldCloudDir:   "/library/jav/SharedActor",
		OldRelDir:     "SharedActor",
		NewCloudDir:   "/library/jav/SharedActor",
		NewRelDir:     "SharedActor",
		OldVideoNames: []string{"OLD-002.mp4"},
		NewVideos: []SyncVideoInput{
			{CloudFilePath: "/library/jav/SharedActor/NEW-002.mp4", FileID: "/library/jav/SharedActor/NEW-002.mp4", FileName: "NEW-002.mp4", Size: 100 << 20, Mtime: 300},
		},
	}, false)
	if err != nil || sameRes.Stats.Created != 1 || sameRes.Stats.OrphansRemoved != 1 {
		t.Fatalf("unexpected same-dir RenameOrRewriteItem result: %+v err=%v", sameRes, err)
	}
	if _, err := os.Stat(oldInSame); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected OLD-002.strm removed")
	}
	if _, err := os.Stat(siblingStrm); err != nil {
		t.Fatalf("expected sibling SIB-001.strm preserved: %v", err)
	}

	// Preview performs zero disk writes.
	previewOut := filepath.Join(t.TempDir(), "preview_strm")
	cfgPrev := testStrmBaseConfig(previewOut)
	prev, err := Preview(cfgPrev, PreviewRequest{
		CategoryID:     "jav",
		CloudTargetDir: "/library/jav/PreviewActor/PRV-001",
		RelDir:         "PreviewActor/PRV-001",
		FileName:       "PRV-001.mp4",
	})
	if err != nil {
		t.Fatalf("Preview failed: %v", err)
	}
	if prev.StrmFileName != "PRV-001.strm" || prev.RelDir != "jav/PreviewActor/PRV-001" || !strings.Contains(prev.Content, "/strm/play/cd2/") {
		t.Fatalf("unexpected PreviewResult: %+v", prev)
	}
	if _, err := os.Stat(previewOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Preview must not create directories or files on disk")
	}
}

func TestSyncFromStorageEmitsSubdirScanProgress(t *testing.T) {
	ctx := context.Background()
	outRoot := filepath.Join(t.TempDir(), "strm")
	cfg := testStrmBaseConfig(outRoot)
	cfg.Categories = []config.CategoryConfig{
		{
			ID:         "jav",
			Name:       "日区",
			Enabled:    true,
			Pipeline:   config.PipelineScrape,
			LibraryDir: "/library/jav",
		},
		{
			ID:         "onlyfans",
			Name:       "OnlyFans",
			Enabled:    true,
			Pipeline:   config.PipelineClean,
			LibraryDir: "/media/OnlyFans",
		},
	}
	cfg.Normalize()

	mc := newMockCloudStorage(config.BackendCD2)
	mc.dirs["/library/jav"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/jav/SSIS-001.mp4", Name: "SSIS-001.mp4", Size: 200 << 20, Mtime: 500}},
	}
	mc.dirs["/media/OnlyFans"] = []mockEntry{
		{entry: storage.Entry{ID: "/media/OnlyFans/Nana_taipei", Name: "Nana_taipei", IsDir: true}},
		{entry: storage.Entry{ID: "/media/OnlyFans/玩偶", Name: "玩偶", IsDir: true}},
	}
	mc.dirs["/media/OnlyFans/Nana_taipei"] = []mockEntry{
		{entry: storage.Entry{ID: "/media/OnlyFans/Nana_taipei/睡衣特辑", Name: "睡衣特辑", IsDir: true}},
	}
	mc.dirs["/media/OnlyFans/Nana_taipei/睡衣特辑"] = []mockEntry{
		{entry: storage.Entry{ID: "/media/OnlyFans/Nana_taipei/睡衣特辑/nana01.mp4", Name: "nana01.mp4", Size: 200 << 20, Mtime: 600}},
	}
	mc.dirs["/media/OnlyFans/玩偶"] = []mockEntry{
		{entry: storage.Entry{ID: "/media/OnlyFans/玩偶/私信", Name: "私信", IsDir: true}},
	}
	mc.dirs["/media/OnlyFans/玩偶/私信"] = []mockEntry{
		{entry: storage.Entry{ID: "/media/OnlyFans/玩偶/私信/doll01.mp4", Name: "doll01.mp4", Size: 200 << 20, Mtime: 700}},
	}

	var scanEvents []SyncProgress
	svc := NewService()
	svc.OnProgress = func(p SyncProgress) {
		if p.Phase == "scan" {
			scanEvents = append(scanEvents, p)
		}
	}

	// Use a 210ms read pacer so each subdirectory exceeds the 200ms in-walk progress throttle,
	// matching real remote cloud ListDir timing without taking long in tests (~1.7s total).
	pacer := storage.NewPacer(210*time.Millisecond, 210*time.Millisecond, 0, false, nil)
	res, err := svc.SyncFromStorage(ctx, cfg, mc, pacer, SyncStorageOptions{}, false)
	if err != nil {
		t.Fatalf("SyncFromStorage failed: %v", err)
	}
	if res.Incomplete {
		t.Fatalf("expected complete scan, warnings=%v", res.Warnings)
	}
	if res.Stats.ScannedDirs != 6 || res.Stats.Created != 3 {
		t.Fatalf("unexpected stats: %+v", res.Stats)
	}

	var (
		sawRoot1       bool
		sawRoot2       bool
		sawCountedScan int
		sawNanaSubdir  bool
		sawDollSubdir  bool
	)
	for _, ev := range scanEvents {
		if ev.Total != 2 || ev.Current < 1 || ev.Current > 2 {
			t.Fatalf("unexpected scan progress bounds: %+v", ev)
		}
		if ev.Message == "扫描云端目录" {
			t.Fatalf("expected descriptive scan message instead of static placeholder: %+v", ev)
		}
		if strings.Contains(ev.Message, "扫描云端目录 (1/2): /library/jav") && ev.Current == 1 && ev.Target == "/library/jav" {
			sawRoot1 = true
		}
		if strings.Contains(ev.Message, "扫描云端目录 (2/2): /media/OnlyFans") && ev.Current == 2 && ev.Target == "/media/OnlyFans" {
			sawRoot2 = true
		}
		if strings.Contains(ev.Message, "已扫描") {
			sawCountedScan++
		}
		if strings.Contains(ev.Message, "已扫描") && strings.Contains(ev.Message, "/media/OnlyFans/Nana_taipei/睡衣特辑") && ev.Target == "/media/OnlyFans/Nana_taipei/睡衣特辑" && ev.Current == 2 {
			sawNanaSubdir = true
		}
		if strings.Contains(ev.Message, "已扫描") && strings.Contains(ev.Message, "/media/OnlyFans/玩偶/私信") && ev.Target == "/media/OnlyFans/玩偶/私信" && ev.Current == 2 {
			sawDollSubdir = true
		}
	}

	if !sawRoot1 || !sawRoot2 {
		t.Fatalf("expected initial root scan events for both targets, got: %+v", scanEvents)
	}
	if sawCountedScan < 5 {
		t.Fatalf("expected live subdirectory scan count updates (>=5), got %d events: %+v", sawCountedScan, scanEvents)
	}
	if !sawNanaSubdir {
		t.Fatalf("expected scan progress for /media/OnlyFans/Nana_taipei/睡衣特辑, got: %+v", scanEvents)
	}
	if !sawDollSubdir {
		t.Fatalf("expected scan progress for /media/OnlyFans/玩偶/私信, got: %+v", scanEvents)
	}
}

func TestSyncFromStorageSkipsVirtualSearchDirAndCleansOrphans(t *testing.T) {
	ctx := context.Background()
	outRoot := filepath.Join(t.TempDir(), "strm")
	cfg := testStrmBaseConfig(outRoot)
	cfg.Strm.LayoutMode = config.StrmLayoutPreserveCategory
	cfg.Strm.CleanOrphans = true

	mc := newMockCloudStorage(config.BackendCD2)
	mc.dirs["/library/jav"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/jav/葵つかさ", Name: "葵つかさ", IsDir: true}},
		{entry: storage.Entry{ID: "/library/jav/[Search]352", Name: "[Search]352", IsDir: true}},
	}
	mc.dirs["/library/jav/葵つかさ"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/jav/葵つかさ/SSIS-352", Name: "SSIS-352", IsDir: true}},
	}
	mc.dirs["/library/jav/葵つかさ/SSIS-352"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/jav/葵つかさ/SSIS-352/SSIS-352.mp4", Name: "SSIS-352.mp4", Size: 200 << 20, Mtime: 1700000000}},
	}
	mc.dirs["/library/jav/[Search]352"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/jav/[Search]352/SSIS-352", Name: "SSIS-352", IsDir: true}},
	}
	mc.dirs["/library/jav/[Search]352/SSIS-352"] = []mockEntry{
		{entry: storage.Entry{ID: "/library/jav/[Search]352/SSIS-352/SSIS-352.mp4", Name: "SSIS-352.mp4", Size: 200 << 20, Mtime: 1700000000}},
	}
	mc.dirs["/library/国产精选"] = nil

	// Pre-create a previously generated fake STRM inside [Search]352 to verify CleanOrphans removes it.
	fakeSearchDir := filepath.Join(outRoot, "jav", "[Search]352", "SSIS-352")
	if err := os.MkdirAll(fakeSearchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeSearchStrm := filepath.Join(fakeSearchDir, "SSIS-352.strm")
	if err := os.WriteFile(fakeSearchStrm, []byte("http://example/fake"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewService()
	clean := true
	res, err := svc.SyncFromStorage(ctx, cfg, mc, nil, SyncStorageOptions{CategoryID: "jav", CleanOrphans: &clean}, false)
	if err != nil {
		t.Fatalf("SyncFromStorage failed: %v", err)
	}
	if res.Stats.TotalVideos != 1 || res.Stats.Created != 1 || res.Stats.OrphansRemoved != 1 {
		t.Fatalf("expected 1 real video created and 1 fake [Search] orphan removed, got %+v", res.Stats)
	}
	realStrm := filepath.Join(outRoot, "jav", "葵つかさ", "SSIS-352", "SSIS-352.strm")
	if _, err := os.Stat(realStrm); err != nil {
		t.Fatalf("expected real STRM %s to exist: %v", realStrm, err)
	}
	if _, err := os.Stat(filepath.Join(outRoot, "jav", "[Search]352")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected fake [Search]352 directory to be removed, stat err=%v", err)
	}
}
