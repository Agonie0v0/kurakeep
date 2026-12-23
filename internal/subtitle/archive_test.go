package subtitle

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func buildTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %q: %v", name, err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("zip write %q: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestIsZipData(t *testing.T) {
	z := buildTestZip(t, map[string][]byte{"a.srt": []byte(sampleSRT)})
	if !IsZipData(z) {
		t.Error("valid zip must be detected")
	}
	if IsZipData([]byte(sampleSRT)) {
		t.Error("plain srt must not be detected as zip")
	}
	if IsZipData([]byte("PK")) {
		t.Error("short bytes must not be detected as zip")
	}
}

func TestExtractBestFromZipSelection(t *testing.T) {
	srtHans := "1\n00:00:01,000 --> 00:00:02,000\n简体中文内容\n"
	srtHant := "1\n00:00:01,000 --> 00:00:02,000\n繁體中文內容\n"
	srtJa := "1\n00:00:01,000 --> 00:00:02,000\n日本語字幕\n"
	vttHans := "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nVTT简体\n"
	srtPart2 := "1\n00:00:01,000 --> 00:00:02,000\n第二分段字幕\n"
	srtOther := "1\n00:00:01,000 --> 00:00:02,000\n其他番号\n"

	z := buildTestZip(t, map[string][]byte{
		"__MACOSX/._SSIS-001.chs.srt": []byte(srtHans),
		"._SSIS-001.chs.srt":          []byte(srtHans),
		"readme.txt":                  []byte("notes"),
		"XYZ-999.chs.srt":             []byte(srtOther),
		"SSIS-001.ja.srt":             []byte(srtJa),
		"SSIS-001.cht.srt":            []byte(srtHant),
		"SSIS-001.chs.vtt":            []byte(vttHans),
		"SSIS-001.chs.srt":            []byte(srtHans),
		"SSIS-001-CD2.chs.srt":        []byte(srtPart2),
	})

	// 默认优先简中 + .srt > .vtt + 匹配番号
	data, name, err := ExtractBestFromZip(z, ExtractHint{Number: "SSIS-001"})
	if err != nil {
		t.Fatalf("ExtractBestFromZip: %v", err)
	}
	if name != "SSIS-001.chs.srt" || string(data) != srtHans {
		t.Errorf("got %q %q, want SSIS-001.chs.srt", name, string(data))
	}

	// 指定 Part=2 优先选中 CD2
	data, name, err = ExtractBestFromZip(z, ExtractHint{Number: "SSIS-001", Part: 2})
	if err != nil || name != "SSIS-001-CD2.chs.srt" || string(data) != srtPart2 {
		t.Errorf("part=2: err=%v name=%q", err, name)
	}

	// 指定期望语言为繁体中文
	data, name, err = ExtractBestFromZip(z, ExtractHint{Number: "SSIS-001", Langs: []string{"zh-Hant"}})
	if err != nil || name != "SSIS-001.cht.srt" || string(data) != srtHant {
		t.Errorf("zh-Hant: err=%v name=%q", err, name)
	}

	// 最高分字幕损坏（HTML 错误页）时自动降级到次高分有效字幕
	zFallback := buildTestZip(t, map[string][]byte{
		"SSIS-001.chs.srt": []byte("<html>not a subtitle</html>"),
		"SSIS-001.cht.srt": []byte(srtHant),
	})
	data, name, err = ExtractBestFromZip(zFallback, ExtractHint{Number: "SSIS-001"})
	if err != nil || name != "SSIS-001.cht.srt" || string(data) != srtHant {
		t.Errorf("fallback on bad top entry: err=%v name=%q", err, name)
	}

	// GBK 编码的中文文件名也能正确识别语言
	gbkName, err := simplifiedchinese.GBK.NewEncoder().String("简体中文/SSIS-001_简体.srt")
	if err != nil {
		t.Fatal(err)
	}
	zGBK := buildTestZip(t, map[string][]byte{
		"SSIS-001.en.srt": []byte(srtJa),
		gbkName:           []byte(srtHans),
	})
	data, name, err = ExtractBestFromZip(zGBK, ExtractHint{Number: "SSIS-001"})
	if err != nil || !strings.Contains(name, "简体") || string(data) != srtHans {
		t.Errorf("gbk entry name: err=%v name=%q", err, name)
	}
}

func TestExtractBestFromZipSecurity(t *testing.T) {
	// 无效 ZIP
	if _, _, err := ExtractBestFromZip([]byte("PK\x03\x04broken"), ExtractHint{}); !errors.Is(err, ErrInvalidZip) {
		t.Errorf("want ErrInvalidZip, got %v", err)
	}
	// 无字幕的 ZIP
	noSub := buildTestZip(t, map[string][]byte{"readme.txt": []byte("hello")})
	if _, _, err := ExtractBestFromZip(noSub, ExtractHint{}); !errors.Is(err, ErrNoSubtitleInZip) {
		t.Errorf("want ErrNoSubtitleInZip, got %v", err)
	}
	// 单文件超限（Zip Bomb 防护：高压缩比零/重复文本）
	huge := append([]byte(sampleSRT), bytes.Repeat([]byte("A"), MaxSubtitleBytes+1024)...)
	bombZip := buildTestZip(t, map[string][]byte{"SSIS-001.chs.srt": huge})
	if _, _, err := ExtractBestFromZip(bombZip, ExtractHint{Number: "SSIS-001"}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("want ErrTooLarge for zip bomb, got %v", err)
	}
	// 累计读取超限（多个无效大字幕合计超过 MaxSubtitleBytes）
	badChunk := bytes.Repeat([]byte("not a valid subtitle line\n"), 120000) // ~3.1 MiB each
	multiBomb := buildTestZip(t, map[string][]byte{
		"a.chs.srt": badChunk,
		"b.cht.srt": badChunk,
	})
	if _, _, err := ExtractBestFromZip(multiBomb, ExtractHint{}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("want ErrTooLarge for cumulative zip read, got %v", err)
	}
	// 超过 100 个条目截断测试：前 100 个是非字幕，第 101 个是字幕，应因截断而不扫描第 101 个
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := 0; i < maxZipEntries; i++ {
		w, _ := zw.Create(fmt.Sprintf("junk_%03d.txt", i))
		_, _ = w.Write([]byte("junk"))
	}
	w, _ := zw.Create("after_limit.srt")
	_, _ = w.Write([]byte(sampleSRT))
	_ = zw.Close()
	if _, _, err := ExtractBestFromZip(buf.Bytes(), ExtractHint{}); !errors.Is(err, ErrNoSubtitleInZip) {
		t.Errorf("entries beyond %d must be skipped, got %v", maxZipEntries, err)
	}
}

func TestRegistryFetchZipAndPreview(t *testing.T) {
	srt1 := "1\n00:00:01,000 --> 00:00:02,000\n第一段简体\n"
	srt2 := "1\n00:00:01,000 --> 00:00:02,000\n第二段繁体\n"
	zipBytes := buildTestZip(t, map[string][]byte{
		"SSIS-001-CD1.chs.srt": []byte(srt1),
		"SSIS-001-CD2.cht.srt": []byte(srt2),
	})

	reg := NewRegistry()
	reg.Register(&fakeProvider{name: "zipsrc", data: zipBytes})

	// Fetch 自动解压
	data, name, err := reg.Fetch(context.Background(), "zipsrc", Result{
		Provider: "zipsrc", Title: "SSIS-001", Filename: "SSIS-001.zip",
	})
	if err != nil {
		t.Fatalf("Fetch zip: %v", err)
	}
	if name != "SSIS-001-CD1.chs.srt" || string(data) != srt1 {
		t.Errorf("Fetch zip got name=%q data=%q", name, string(data))
	}

	// FetchWithHint 精确指定 Part=2 & Lang=zh-Hant
	data, name, err = reg.FetchWithHint(context.Background(), "zipsrc", Result{
		Provider: "zipsrc", Filename: "pack.zip",
	}, ExtractHint{Number: "SSIS-001", Part: 2, Langs: []string{"zh-Hant"}})
	if err != nil || name != "SSIS-001-CD2.cht.srt" || string(data) != srt2 {
		t.Errorf("FetchWithHint got err=%v name=%q data=%q", err, name, string(data))
	}

	// FetchPreview 返回 PreviewResult + filename + rawSize
	prev, fname, rawSize, err := reg.FetchPreview(context.Background(), "zipsrc", Result{
		Provider: "zipsrc", Title: "SSIS-001", Filename: "SSIS-001.zip",
	}, 10)
	if err != nil {
		t.Fatalf("FetchPreview: %v", err)
	}
	if fname != "SSIS-001-CD1.chs.srt" || rawSize != len(srt1) || prev.Format != "srt" || prev.Cues != 1 {
		t.Errorf("FetchPreview bad result: fname=%q rawSize=%d prev=%+v", fname, rawSize, prev)
	}
}
