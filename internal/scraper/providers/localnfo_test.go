package providers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const nfoTestFull = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<movie>
  <title>SSIS-001 本地测试标题</title>
  <originaltitle>ローカルテスト</originaltitle>
  <plot>本地剧情简介</plot>
  <year>2021</year>
  <premiered>2021-02-03</premiered>
  <runtime>120</runtime>
  <rating>7.5</rating>
  <num>SSIS-001</num>
  <studio>Studio S1</studio>
  <label>Label L</label>
  <set><name>Series Z</name></set>
  <director>Dir A</director>
  <actor><name>演员甲</name><role>x</role><thumb>a.jpg</thumb></actor>
  <actor><name>演员乙</name></actor>
  <genre>剧情</genre><genre>巨乳</genre>
  <tag>自定义</tag>
  <thumb aspect="poster">poster.jpg</thumb>
  <thumb>cover.jpg</thumb>
  <fanart><thumb>fanart1.jpg</thumb><thumb>https://img.example/f2.jpg</thumb></fanart>
  <trailer>https://v.example/t.mp4</trailer>
</movie>`

func nfoWrite(t *testing.T, path, content string, bom bool) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data := []byte(content)
	if bom {
		data = append([]byte("\xef\xbb\xbf"), data...)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLocalNFOSearchDirAndGetMovie(t *testing.T) {
	dir := t.TempDir()
	nfoPath := filepath.Join(dir, "movie.nfo")
	nfoWrite(t, nfoPath, nfoTestFull, true) // BOM tolerated
	p := NewLocalNFO(Options{})
	if p.Name() != "LOCAL_NFO" {
		t.Fatalf("name = %s", p.Name())
	}
	cands, err := p.Search(context.Background(), Query{Number: "ssis001", Identity: metadata.NumberIdentity{QueryAliases: []string{"SSIS-001"}}, Dir: dir})
	if err != nil || len(cands) != 1 {
		t.Fatalf("search: %v %v", cands, err)
	}
	c := cands[0]
	if c.ID != nfoPath || c.Provider != "LOCAL_NFO" || c.Number != "SSIS-001" || c.ReleaseDate != "2021-02-03" {
		t.Fatalf("candidate = %+v", c)
	}
	m, err := p.GetMovie(context.Background(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title != "SSIS-001 本地测试标题" || m.OriginalTitle != "ローカルテスト" || m.Summary != "本地剧情简介" || m.Runtime != 120 || m.Score != 7.5 {
		t.Fatalf("movie = %+v", m)
	}
	if m.Maker != "Studio S1" || m.Label != "Label L" || m.Series != "Series Z" || m.Director != "Dir A" {
		t.Fatalf("maker/label/series = %s %s %s %s", m.Maker, m.Label, m.Series, m.Director)
	}
	if len(m.Actors) != 2 || m.Actors[0] != "演员甲" || len(m.Genres) != 2 || len(m.Tags) != 3 {
		t.Fatalf("actors/genres/tags = %v %v %v", m.Actors, m.Genres, m.Tags)
	}
	if m.PosterURL != filepath.Join(dir, "poster.jpg") || m.CoverURL != filepath.Join(dir, "cover.jpg") {
		t.Fatalf("images = %s %s", m.PosterURL, m.CoverURL)
	}
	if len(m.ExtraFanart) != 2 || m.ExtraFanart[1] != "https://img.example/f2.jpg" || m.TrailerURL != "https://v.example/t.mp4" {
		t.Fatalf("fanart/trailer = %v %s", m.ExtraFanart, m.TrailerURL)
	}
	if m.SourceIDs["LOCAL_NFO"] != nfoPath {
		t.Fatalf("source ids = %v", m.SourceIDs)
	}
}

func TestLocalNFOSearchBasenameNFO(t *testing.T) {
	dir := t.TempDir()
	nfoWrite(t, filepath.Join(dir, "SSIS-001.nfo"), `<movie><title>Foo</title><num>SSIS-001</num></movie>`, false)
	p := NewLocalNFO(Options{})
	cands, err := p.Search(context.Background(), Query{Number: "SSIS-001", Dir: dir})
	if err != nil || len(cands) != 1 || cands[0].Title != "Foo" {
		t.Fatalf("got %v %v", cands, err)
	}
}

func TestLocalNFOIdentityMismatch(t *testing.T) {
	dir := t.TempDir()
	nfoWrite(t, filepath.Join(dir, "movie.nfo"), `<movie><title>Other</title><num>ABP-999</num></movie>`, false)
	p := NewLocalNFO(Options{})
	cands, err := p.Search(context.Background(), Query{Number: "SSIS-001", Dir: dir})
	if err != nil || cands != nil {
		t.Fatalf("mismatch must yield nothing: %v %v", cands, err)
	}
}

func TestLocalNFOTitleAndDirNameMatching(t *testing.T) {
	root := t.TempDir()
	// matched by title token
	nfoWrite(t, filepath.Join(root, "x1", "movie.nfo"), `<movie><title>SSIS-001 Title</title></movie>`, false)
	// matched by dir name only
	nfoWrite(t, filepath.Join(root, "SSIS-002 [中文字幕]", "movie.nfo"), `<movie><title>No Number</title></movie>`, false)
	p := NewLocalNFO(Options{})
	if cs, _ := p.Search(context.Background(), Query{Number: "SSIS-001", Dir: filepath.Join(root, "x1")}); len(cs) != 1 {
		t.Fatalf("title token: %v", cs)
	}
	if cs, _ := p.Search(context.Background(), Query{Number: "SSIS-002", Dir: filepath.Join(root, "SSIS-002 [中文字幕]")}); len(cs) != 1 {
		t.Fatalf("dir name: %v", cs)
	}
	if cs, _ := p.Search(context.Background(), Query{Number: "SSIS-003", Dir: filepath.Join(root, "x1")}); cs != nil {
		t.Fatalf("unexpected: %v", cs)
	}
}

func TestLocalNFORoots(t *testing.T) {
	root1, root2 := t.TempDir(), t.TempDir()
	nfoWrite(t, filepath.Join(root1, "SSIS-001", "movie.nfo"), `<movie><title>A</title><id>SSIS-001</id></movie>`, false)
	nfoWrite(t, filepath.Join(root1, "ABP-123", "movie.nfo"), `<movie><title>B</title><id>ABP-123</id></movie>`, false)
	nfoWrite(t, filepath.Join(root2, "whatever", "x.nfo"), `<movie><title>C</title><uniqueid type="num">SSIS-001</uniqueid></movie>`, false)
	p := NewLocalNFO(Options{Extra: map[string]string{"roots": root1 + string(os.PathListSeparator) + root2}})
	cands, err := p.Search(context.Background(), Query{Number: "SSIS-001"})
	if err != nil || len(cands) != 2 {
		t.Fatalf("roots: %v %v", cands, err)
	}
	titles := cands[0].Title + cands[1].Title
	if !strings.Contains(titles, "A") || !strings.Contains(titles, "C") || strings.Contains(titles, "B") {
		t.Fatalf("titles = %s", titles)
	}
	if cs, err := p.Search(context.Background(), Query{Number: "NONE-001"}); err != nil || cs != nil {
		t.Fatalf("no-result: %v %v", cs, err)
	}
}

func TestLocalNFOLocalImageProbe(t *testing.T) {
	dir := t.TempDir()
	nfoWrite(t, filepath.Join(dir, "movie.nfo"), `<movie><title>T</title><num>SSIS-001</num></movie>`, false)
	nfoWrite(t, filepath.Join(dir, "poster.jpg"), "x", false)
	nfoWrite(t, filepath.Join(dir, "fanart.png"), "x", false)
	m, err := NewLocalNFO(Options{}).GetMovie(context.Background(), filepath.Join(dir, "movie.nfo"))
	if err != nil {
		t.Fatal(err)
	}
	if m.PosterURL != filepath.Join(dir, "poster.jpg") || m.CoverURL != filepath.Join(dir, "fanart.png") {
		t.Fatalf("images = %s %s", m.PosterURL, m.CoverURL)
	}
}

func TestLocalNFONotFoundAndInvalid(t *testing.T) {
	p := NewLocalNFO(Options{})
	missing := filepath.Join(t.TempDir(), "nope.nfo")
	if _, err := p.GetMovie(context.Background(), missing); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if _, err := p.GetMovie(context.Background(), filepath.Join(t.TempDir(), "x.txt")); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("non-nfo path must be rejected, got %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad.nfo")
	nfoWrite(t, bad, "not xml at all", false)
	if _, err := p.GetMovie(context.Background(), bad); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestLocalNFOHTMLEntitiesTolerated(t *testing.T) {
	dir := t.TempDir()
	nfoWrite(t, filepath.Join(dir, "movie.nfo"), `<movie><title>A&nbsp;B &amp; C</title><num>SSIS-001</num></movie>`, false)
	m, err := NewLocalNFO(Options{}).GetMovie(context.Background(), filepath.Join(dir, "movie.nfo"))
	if err != nil || !strings.Contains(m.Title, "B & C") {
		t.Fatalf("got %+v %v", m, err)
	}
}

func TestLocalNFORegistered(t *testing.T) {
	p, ok := New("local_nfo", Options{})
	if !ok || p.Name() != "LOCAL_NFO" {
		t.Fatalf("registry: %v %v", p, ok)
	}
}
