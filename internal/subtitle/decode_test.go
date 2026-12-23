package subtitle

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

const sampleSRT = "1\n00:00:01,000 --> 00:00:02,500\n你好，世界\n\n2\n00:00:03,000 --> 00:00:04,000\nこんにちは\n"

const sampleASS = "[Script Info]\nTitle: x\n\n[Events]\nFormat: Layer, Start, End, Style, Text\nDialogue: 0,0:00:01.00,0:00:02.00,Default,你好\nDialogue: 0,0:00:03.00,0:00:04.00,Default,再见\n"

func utf16Bytes(s string, be bool, bom bool) []byte {
	var out []byte
	put := func(u uint16) {
		if be {
			out = append(out, byte(u>>8), byte(u))
		} else {
			out = append(out, byte(u), byte(u>>8))
		}
	}
	if bom {
		put(0xFEFF)
	}
	for _, u := range utf16.Encode([]rune(s)) {
		put(u)
	}
	return out
}

func TestDecode(t *testing.T) {
	gbk, err := simplifiedchinese.GBK.NewEncoder().String(sampleSRT[:30] + "你好，世界\n")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		data []byte
		enc  Encoding
		want string
	}{
		{"utf8", []byte(sampleSRT), EncUTF8, sampleSRT},
		{"utf8bom", append([]byte{0xEF, 0xBB, 0xBF}, sampleSRT...), EncUTF8BOM, sampleSRT},
		{"utf16le", utf16Bytes(sampleSRT, false, true), EncUTF16LE, sampleSRT},
		{"utf16be", utf16Bytes(sampleSRT, true, true), EncUTF16BE, sampleSRT},
		{"utf16le-nobom-ascii", utf16Bytes(sampleSRT[:30], false, false), EncUTF16LE, sampleSRT[:30]},
		{"utf16be-nobom-ascii", utf16Bytes(sampleSRT[:30], true, false), EncUTF16BE, sampleSRT[:30]},
		{"utf16le-nobom-cjk", utf16Bytes(sampleSRT, false, false), EncUTF16LE, sampleSRT},
		{"utf16be-nobom-cjk", utf16Bytes(sampleSRT, true, false), EncUTF16BE, sampleSRT},
		{"gbk", []byte(gbk), EncGBK, sampleSRT[:30] + "你好，世界\n"},
	}
	for _, c := range cases {
		got, enc, err := Decode(c.data)
		if err != nil || enc != c.enc || got != c.want {
			t.Errorf("%s: enc=%s err=%v got=%q", c.name, enc, err, got)
		}
	}
	if _, _, err := Decode(nil); !errors.Is(err, ErrEmpty) {
		t.Errorf("empty: %v", err)
	}
	if _, _, err := Decode(make([]byte, MaxSubtitleBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("too large: %v", err)
	}
	// 随机/二进制垃圾不能 panic，且应报错
	garbage := []byte{0x00, 0xFF, 0x81, 0x01, 0x02, 0xFE, 0x80, 0x90, 0xA0, 0x03, 0x04, 0xFF, 0xFF, 0x00, 0x05}
	if _, _, err := Decode(garbage); !errors.Is(err, ErrUnknownEncoding) {
		t.Errorf("garbage: %v", err)
	}
	for i := 0; i < 256; i++ {
		b := bytes.Repeat([]byte{byte(i), byte(255 - i), 0x41}, 40)
		_, _, _ = Decode(b)
		_, _ = Preview(b, 10)
	}
}

func TestConvertAndEncode(t *testing.T) {
	out, enc, err := ConvertToUTF8(utf16Bytes("a\r\nb\rc\n00:00:01,000 --> 00:00:02,000\n", false, true))
	if err != nil || enc != EncUTF16LE || string(out) != "a\nb\nc\n00:00:01,000 --> 00:00:02,000\n" {
		t.Fatalf("convert: %q %s %v", out, enc, err)
	}
	if bytes.HasPrefix(Encode("\uFEFFx"), []byte{0xEF}) {
		t.Error("Encode must not emit BOM")
	}
	if _, _, err := ConvertToUTF8(nil); err == nil {
		t.Error("want error")
	}
}

func TestPreview(t *testing.T) {
	p, err := Preview([]byte(strings.ReplaceAll(sampleSRT, "\n", "\r\n")), 4)
	if err != nil {
		t.Fatal(err)
	}
	if p.Format != "srt" || p.Cues != 2 || p.TotalLines != 7 || !p.Truncated || len(p.Lines) != 4 || p.Encoding != EncUTF8 {
		t.Errorf("srt preview: %+v", p)
	}
	p, err = Preview([]byte(sampleASS), 100)
	if err != nil || p.Format != "ass" || p.Cues != 2 || p.Truncated {
		t.Errorf("ass preview: %+v %v", p, err)
	}
	p, err = Preview([]byte("WEBVTT\n\n00:01.000 --> 00:02.000\nhi\n"), 0)
	if err != nil || p.Format != "vtt" || p.Cues != 1 {
		t.Errorf("vtt preview: %+v %v", p, err)
	}
	p, err = Preview([]byte("just some text\n"), 10)
	if err != nil || p.Format != "unknown" {
		t.Errorf("unknown preview: %+v %v", p, err)
	}
	if _, err := Preview([]byte{}, 10); err == nil {
		t.Error("empty should error")
	}
}

func TestEdit(t *testing.T) {
	out, err := Edit([]byte(sampleSRT), "\uFEFF"+strings.ReplaceAll(sampleSRT, "\n", "\r\n"))
	if err != nil || string(out) != sampleSRT {
		t.Fatalf("edit ok: %q %v", out, err)
	}
	if out, err := Edit(nil, sampleASS); err != nil || string(out) != sampleASS {
		t.Errorf("edit ass: %v", err)
	}
	bad := map[string]string{"empty": "  \n", "nofmt": "hello world", "utf8": "00:00:01,000 --> 00:00:02,000\n\xff\xfe"}
	want := map[string]error{"empty": ErrEmpty, "nofmt": ErrInvalidFormat, "utf8": ErrInvalidUTF8}
	for k, v := range bad {
		if _, err := Edit(nil, v); !errors.Is(err, want[k]) {
			t.Errorf("%s: got %v want %v", k, err, want[k])
		}
	}
	if _, err := Edit(nil, sampleSRT+strings.Repeat("x", MaxSubtitleBytes)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("too large: %v", err)
	}
}

func TestValidateDownloaded(t *testing.T) {
	if err := ValidateDownloaded([]byte(sampleSRT)); err != nil {
		t.Error(err)
	}
	if err := ValidateDownloaded([]byte("<!DOCTYPE html><html><body>Error 403</body></html>")); !errors.Is(err, ErrHTMLContent) {
		t.Errorf("html: %v", err)
	}
	if err := ValidateDownloaded([]byte("PK\x03\x04\x00\x00\x00zipdata")); err == nil {
		t.Error("zip should be rejected")
	}
}

func TestDecodeEastAsianEncodings(t *testing.T) {
	// 短 GBK 中文绝不能被 Shift-JIS 误解成半角片假名
	shortGBKText := "1\n00:00:01,000 --> 00:00:03,000\n中文字幕测试\n"
	shortGBKBytes, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(shortGBKText))
	if err != nil {
		t.Fatalf("encode short GBK: %v", err)
	}
	if got, enc, err := Decode(shortGBKBytes); err != nil || enc != EncGBK || got != shortGBKText {
		t.Fatalf("short GBK decode = (%q, %s, %v), want (%q, %s, nil)", got, enc, err, shortGBKText, EncGBK)
	}

	// Shift-JIS 日文字幕（含大量假名，GB18030 解码会产生异常字符或无假名）
	jpSRT := "1\n00:00:01,000 --> 00:00:03,000\nおはようございます、今日もよろしくおねがいします。\n\n2\n00:00:04,000 --> 00:00:06,000\nありがとう、またあした会いましょう。\n"
	sjisBytes, err := japanese.ShiftJIS.NewEncoder().Bytes([]byte(jpSRT))
	if err != nil {
		t.Fatalf("encode Shift-JIS: %v", err)
	}
	got, enc, err := Decode(sjisBytes)
	if err != nil || enc != EncShiftJIS || got != jpSRT {
		t.Fatalf("Shift-JIS decode = (%q, %s, %v), want (%q, %s, nil)", got, enc, err, jpSRT, EncShiftJIS)
	}

	eucBytes, err := japanese.EUCJP.NewEncoder().Bytes([]byte(jpSRT))
	if err != nil {
		t.Fatalf("encode EUC-JP: %v", err)
	}
	got, enc, err = Decode(eucBytes)
	if err != nil || enc != EncEUCJP || got != jpSRT {
		t.Fatalf("EUC-JP decode = (%q, %s, %v), want (%q, %s, nil)", got, enc, err, jpSRT, EncEUCJP)
	}

	// Big5 繁体中文字幕（包含 Big5 专有字节序列）
	big5SRT := "1\n00:00:01,000 --> 00:00:03,000\n這是一段繁體中文字幕測試，請確認編碼正確顯示！\n\n2\n00:00:04,000 --> 00:00:06,000\n謝謝觀賞，下回見。\n"
	big5Bytes, err := traditionalchinese.Big5.NewEncoder().Bytes([]byte(big5SRT))
	if err != nil {
		t.Fatalf("encode Big5: %v", err)
	}
	got, enc, err = Decode(big5Bytes)
	if err != nil {
		t.Fatalf("Big5 decode failed: %v", err)
	}
	if !strings.Contains(got, "00:00:01,000 --> 00:00:03,000") {
		t.Fatalf("Big5 decoded text missing timeline: enc=%s got=%q", enc, got)
	}
}

type stubBytesProvider struct {
	name string
	data []byte
	file string
}

func (s stubBytesProvider) Name() string                                       { return s.name }
func (s stubBytesProvider) Search(context.Context, Query) ([]Result, error)    { return nil, nil }
func (s stubBytesProvider) Download(context.Context, Result) ([]byte, string, error) {
	return s.data, s.file, nil
}

func TestRegistryFetchGunzip(t *testing.T) {
	var gzBuf bytes.Buffer
	zw := gzip.NewWriter(&gzBuf)
	if _, err := zw.Write([]byte(sampleSRT)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	reg := NewRegistry()
	reg.Register(stubBytesProvider{name: "xunlei", data: gzBuf.Bytes(), file: "FNS-154.srt.gz"})

	got, name, err := reg.Fetch(context.Background(), "xunlei", Result{Provider: "xunlei", Filename: "FNS-154.srt.gz"})
	if err != nil {
		t.Fatalf("Fetch gunzip failed: %v", err)
	}
	if string(got) != sampleSRT || name != "FNS-154.srt" {
		t.Fatalf("Fetch gunzip = (%q, %q), want (%q, %q)", string(got), name, sampleSRT, "FNS-154.srt")
	}

	// 损坏的 gzip 头部必须返回 ErrUnknownEncoding
	regBad := NewRegistry()
	regBad.Register(stubBytesProvider{name: "xunlei", data: []byte{0x1F, 0x8B, 0x08, 0x00, 0xDE, 0xAD}, file: "bad.srt"})
	if _, _, err := regBad.Fetch(context.Background(), "xunlei", Result{Provider: "xunlei"}); !errors.Is(err, ErrUnknownEncoding) {
		t.Fatalf("broken gzip err = %v, want ErrUnknownEncoding", err)
	}
}
