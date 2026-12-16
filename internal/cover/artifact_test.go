package cover

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/nfo"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

func TestCleanArtifactPath(t *testing.T) {
	good := map[string]string{
		"poster.jpg":                      "poster.jpg",
		"extrafanart/extrafanart-1.jpg":   "extrafanart/extrafanart-1.jpg",
		`extrafanart\extrafanart-2.jpg`:   "extrafanart/extrafanart-2.jpg",
		"  trailer.mp4 ":                  "trailer.mp4",
		"Subs/ABC-123.zh-Hans.srt":        "Subs/ABC-123.zh-Hans.srt",
	}
	for in, want := range good {
		got, err := CleanArtifactPath(in)
		if err != nil || got != want {
			t.Errorf("CleanArtifactPath(%q) = (%q, %v), want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "/abs.jpg", "../x.jpg", "a/../../x", "a//b.jpg", "./a.jpg", "C:/x.jpg", "a/b/", "a\x00b.jpg", "x:y"} {
		if got, err := CleanArtifactPath(bad); err == nil {
			t.Errorf("CleanArtifactPath(%q) = %q, want error", bad, got)
		}
	}
}

func TestDeliverArtifactLocalStrmNestedAndPolicies(t *testing.T) {
	svc := NewService(t.TempDir())
	root := t.TempDir()
	ctx := context.Background()

	deliver := func(rel string, data string, policy string) ([]string, []string, error) {
		return svc.DeliverArtifact(ctx, root, "", config.CoverModeLocalStrm, "Actor/ABC-123", "", rel, []byte(data), policy, nil, nil)
	}

	delivered, warns, err := deliver("extrafanart/extrafanart-1.jpg", "img1", "fail_if_exists")
	if err != nil || len(warns) != 0 || !slices.Equal(delivered, []string{"extrafanart/extrafanart-1.jpg"}) {
		t.Fatalf("nested deliver = (%v, %v, %v)", delivered, warns, err)
	}
	got, err := os.ReadFile(filepath.Join(root, "Actor", "ABC-123", "extrafanart", "extrafanart-1.jpg"))
	if err != nil || string(got) != "img1" {
		t.Fatalf("nested file = (%q, %v)", got, err)
	}
	for _, name := range []string{"thumb.jpg", "trailer.mp4", "poster.jpg"} {
		if d, w, e := deliver(name, "data-"+name, "fail_if_exists"); e != nil || len(w) != 0 || len(d) != 1 {
			t.Fatalf("deliver %s = (%v, %v, %v)", name, d, w, e)
		}
	}

	// fail_if_exists keeps the original and warns.
	d, w, _ := deliver("thumb.jpg", "NEW", "fail_if_exists")
	if len(d) != 0 || len(w) != 1 || !strings.Contains(w[0], "已存在") {
		t.Fatalf("fail_if_exists = (%v, %v)", d, w)
	}
	// fill_missing keeps the original, reports it as present, no warning.
	d, w, _ = deliver("thumb.jpg", "NEW", "fill_missing")
	if len(d) != 1 || len(w) != 0 {
		t.Fatalf("fill_missing = (%v, %v)", d, w)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "Actor", "ABC-123", "thumb.jpg")); string(b) != "data-thumb.jpg" {
		t.Fatalf("fill_missing modified file: %q", b)
	}
	// overwrite replaces atomically and leaves no temp files.
	d, w, _ = deliver("thumb.jpg", "NEW", "overwrite")
	if len(d) != 1 || len(w) != 0 {
		t.Fatalf("overwrite = (%v, %v)", d, w)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "Actor", "ABC-123", "thumb.jpg")); string(b) != "NEW" {
		t.Fatalf("overwrite content: %q", b)
	}
	entries, _ := os.ReadDir(filepath.Join(root, "Actor", "ABC-123"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".kk_tmp_") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}

	// Traversal / invalid inputs never write outside root.
	for _, rel := range []string{"../escape.jpg", "a/../../escape.jpg", "/abs.jpg"} {
		d, w, e := deliver(rel, "x", "overwrite")
		if e != nil || len(d) != 0 || len(w) != 1 {
			t.Fatalf("deliver(%q) = (%v, %v, %v)", rel, d, w, e)
		}
	}
	d, w, _ = svc.DeliverArtifact(ctx, root, "", config.CoverModeLocalStrm, "../../etc", "", "poster.jpg", []byte("x"), "overwrite", nil, nil)
	if len(d) != 0 || len(w) != 1 {
		t.Fatalf("relDir traversal = (%v, %v)", d, w)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape.jpg")); err == nil {
		t.Fatal("escape.jpg written outside root")
	}
	// Empty data is a no-op; missing root warns.
	if d, w, e := svc.DeliverArtifact(ctx, root, "", "", "x", "", "poster.jpg", nil, "overwrite", nil, nil); d != nil || w != nil || e != nil {
		t.Fatalf("empty data = (%v, %v, %v)", d, w, e)
	}
	if _, w, _ := svc.DeliverArtifact(ctx, "", "", config.CoverModeLocalStrm, "x", "", "poster.jpg", []byte("x"), "overwrite", nil, nil); len(w) != 1 {
		t.Fatalf("missing root warnings = %v", w)
	}
}

func TestDeliverArtifactMetadataDirMode(t *testing.T) {
	svc := NewService(t.TempDir())
	strmRoot, metaRoot := t.TempDir(), t.TempDir()
	ctx := context.Background()

	d, w, err := svc.DeliverArtifact(ctx, strmRoot, metaRoot, ModeMetadataDir, "ABC-123", "dir-1", "extrafanart/extrafanart-1.jpg", []byte("x"), "overwrite", nil, nil)
	if err != nil || len(w) != 0 || !slices.Equal(d, []string{"metadata:extrafanart/extrafanart-1.jpg"}) {
		t.Fatalf("metadata deliver = (%v, %v, %v)", d, w, err)
	}
	if _, err := os.Stat(filepath.Join(metaRoot, "ABC-123", "extrafanart", "extrafanart-1.jpg")); err != nil {
		t.Fatalf("metadata file missing: %v", err)
	}
	// metadata_dir must not touch the STRM tree.
	if entries, _ := os.ReadDir(strmRoot); len(entries) != 0 {
		t.Fatalf("strm root polluted: %v", entries)
	}
	// Missing metadata root warns and writes nothing.
	d, w, _ = svc.DeliverArtifact(ctx, strmRoot, "", ModeMetadataDir, "ABC-123", "", "poster.jpg", []byte("x"), "overwrite", nil, nil)
	if len(d) != 0 || len(w) != 1 {
		t.Fatalf("missing metadata root = (%v, %v)", d, w)
	}
}

func TestDeliverArtifactCloudAndBothWithLocalBackend(t *testing.T) {
	svc := NewService(t.TempDir())
	strmRoot := t.TempDir()
	cloudRoot := t.TempDir()
	client, err := storage.NewLocalClient(cloudRoot)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	target, err := storage.EnsureDir(ctx, client, "/", "lib/ABC-123", nil)
	if err != nil {
		t.Fatal(err)
	}

	d, w, fatal := svc.DeliverArtifact(ctx, strmRoot, "", config.CoverModeBoth, "ABC-123", target, "extrafanart/extrafanart-1.jpg", []byte("v1"), "fail_if_exists", client, nil)
	if fatal != nil || len(w) != 0 || !slices.Equal(d, []string{"extrafanart/extrafanart-1.jpg", "cloud:extrafanart/extrafanart-1.jpg"}) {
		t.Fatalf("both deliver = (%v, %v, %v)", d, w, fatal)
	}
	if b, err := os.ReadFile(filepath.Join(cloudRoot, "lib", "ABC-123", "extrafanart", "extrafanart-1.jpg")); err != nil || string(b) != "v1" {
		t.Fatalf("cloud nested file = (%q, %v)", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(strmRoot, "ABC-123", "extrafanart", "extrafanart-1.jpg")); err != nil || string(b) != "v1" {
		t.Fatalf("local nested file = (%q, %v)", b, err)
	}

	// Cloud policies (LocalClient implements FileReplaceClient).
	d, w, _ = svc.DeliverArtifact(ctx, "", "", config.CoverModeCloud, "ABC-123", target, "poster.jpg", []byte("p1"), "fail_if_exists", client, nil)
	if len(d) != 1 || len(w) != 0 {
		t.Fatalf("cloud create = (%v, %v)", d, w)
	}
	d, w, _ = svc.DeliverArtifact(ctx, "", "", config.CoverModeCloud, "ABC-123", target, "poster.jpg", []byte("p2"), "fail_if_exists", client, nil)
	if len(d) != 0 || len(w) != 1 || !strings.Contains(w[0], "失败") {
		t.Fatalf("cloud fail_if_exists = (%v, %v)", d, w)
	}
	d, w, _ = svc.DeliverArtifact(ctx, "", "", config.CoverModeCloud, "ABC-123", target, "poster.jpg", []byte("p3"), "fill_missing", client, nil)
	if len(d) != 1 || len(w) != 0 {
		t.Fatalf("cloud fill_missing = (%v, %v)", d, w)
	}
	if b, _ := os.ReadFile(filepath.Join(cloudRoot, "lib", "ABC-123", "poster.jpg")); string(b) != "p1" {
		t.Fatalf("fill_missing changed cloud file: %q", b)
	}
	d, w, _ = svc.DeliverArtifact(ctx, "", "", config.CoverModeCloud, "ABC-123", target, "poster.jpg", []byte("p4"), "overwrite", client, nil)
	if len(d) != 1 || len(w) != 0 {
		t.Fatalf("cloud overwrite = (%v, %v)", d, w)
	}
	if b, _ := os.ReadFile(filepath.Join(cloudRoot, "lib", "ABC-123", "poster.jpg")); string(b) != "p4" {
		t.Fatalf("cloud overwrite content: %q", b)
	}
	entries, _ := os.ReadDir(filepath.Join(cloudRoot, "lib", "ABC-123"))
	for _, e := range entries {
		if storage.IsBackupName(e.Name()) || strings.HasPrefix(e.Name(), ".kk_tmp_") {
			t.Fatalf("leftover temp/backup %s", e.Name())
		}
	}

	// Missing target dir / client produce warnings only.
	if _, w, _ := svc.DeliverArtifact(ctx, "", "", config.CoverModeCloud, "x", "", "poster.jpg", []byte("x"), "overwrite", client, nil); len(w) != 1 {
		t.Fatalf("missing target dir warnings = %v", w)
	}
	if _, w, _ := svc.DeliverArtifact(ctx, "", "", config.CoverModeCloud, "x", "/lib", "poster.jpg", []byte("x"), "overwrite", nil, nil); len(w) != 1 {
		t.Fatalf("nil client warnings = %v", w)
	}
}

// listUploadClient lacks FileReplaceClient so DeliverArtifact must use the generic storage.ReplaceFile.
type listUploadClient struct {
	storage.Client
	existing map[string]string // name -> id
	uploads  []string
	failWith error
}

func (c *listUploadClient) ListDir(context.Context, string) ([]storage.Entry, error) {
	var out []storage.Entry
	for n, id := range c.existing {
		out = append(out, storage.Entry{ID: id, Name: n})
	}
	return out, nil
}
func (c *listUploadClient) Mkdir(_ context.Context, parentID, name string, _ *storage.Pacer) (string, error) {
	return parentID + "/" + name, nil
}
func (c *listUploadClient) BackendName() string { return "cd2" }
func (c *listUploadClient) UploadFile(_ context.Context, _, name string, _ []byte, _ *storage.Pacer) (string, error) {
	c.uploads = append(c.uploads, name)
	if c.failWith != nil {
		return "", c.failWith
	}
	return "new-" + name, nil
}

func TestDeliverArtifactGenericReplaceAndFatalStop(t *testing.T) {
	svc := NewService(t.TempDir())
	ctx := context.Background()

	c := &listUploadClient{existing: map[string]string{"poster.jpg": "/d/poster.jpg"}}
	d, w, fatal := svc.DeliverArtifact(ctx, "", "", config.CoverModeCloud, "x", "/d", "poster.jpg", []byte("x"), "fill_missing", c, nil)
	if fatal != nil || len(w) != 0 || len(d) != 1 || len(c.uploads) != 0 {
		t.Fatalf("generic fill_missing = (%v, %v, %v) uploads=%v", d, w, fatal, c.uploads)
	}

	stopClient := &listUploadClient{existing: map[string]string{}, failWith: &storage.StopRunError{Message: "操作次数已达上限"}}
	d, w, fatal = svc.DeliverArtifact(ctx, "", "", config.CoverModeCloud, "x", "/d", "trailer.mp4", []byte("x"), "overwrite", stopClient, nil)
	var stopErr *storage.StopRunError
	if !errors.As(fatal, &stopErr) || len(d) != 0 || len(w) == 0 || !strings.Contains(w[len(w)-1], "[中断]") {
		t.Fatalf("expected fatal stop, got (%v, %v, %v)", d, w, fatal)
	}

	cctx, cancel := context.WithCancel(ctx)
	cancel()
	_, w, fatal = svc.DeliverArtifact(cctx, "", "", config.CoverModeCloud, "x", "/d", "poster.jpg", []byte("x"), "overwrite", &listUploadClient{}, nil)
	if !errors.Is(fatal, context.Canceled) || len(w) == 0 {
		t.Fatalf("canceled ctx = (%v, %v)", w, fatal)
	}
}

func TestMergeMovieNFOPreservesLockedAndUnknown(t *testing.T) {
	existing := []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<movie>
  <title>我的自定义标题</title>
  <plot>old plot</plot>
  <dateadded>2024-01-02 03:04:05</dateadded>
  <customtag attr="1"><child>keep</child></customtag>
</movie>`)
	incoming := &nfo.Document{Title: "Scraped Title", Plot: "new plot", Studio: "S1"}
	out, err := MergeMovieNFO(existing, incoming, []string{"title"})
	if err != nil {
		t.Fatalf("MergeMovieNFO: %v", err)
	}
	doc, err := nfo.Parse(out)
	if err != nil {
		t.Fatalf("parse merged: %v", err)
	}
	if doc.Title != "我的自定义标题" || doc.Plot != "new plot" || doc.Studio != "S1" || doc.DateAdded != "2024-01-02 03:04:05" {
		t.Fatalf("merged doc = %+v", doc)
	}
	if !strings.Contains(string(out), `<customtag attr="1">`) || !strings.Contains(string(out), "keep") {
		t.Fatalf("unknown node lost:\n%s", out)
	}
	// Garbage existing content falls back to incoming.
	out2, err := MergeMovieNFO([]byte("not xml"), incoming, []string{"title"})
	if err != nil || !strings.Contains(string(out2), "Scraped Title") {
		t.Fatalf("garbage existing = (%s, %v)", out2, err)
	}
	if _, err := RenderMovieNFO(nil); err == nil {
		t.Fatal("RenderMovieNFO(nil) must fail")
	}
	if _, err := MergeMovieNFO(nil, nil, nil); err == nil {
		t.Fatal("MergeMovieNFO(nil incoming) must fail")
	}
}
