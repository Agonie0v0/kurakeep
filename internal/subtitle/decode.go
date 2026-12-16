package subtitle

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// MaxSubtitleBytes 是字幕输入/输出的最大字节数（5 MiB）。
const MaxSubtitleBytes = 5 << 20

// Encoding 表示检测到的字幕文本编码。
type Encoding string

const (
	EncUTF8    Encoding = "utf-8"
	EncUTF8BOM Encoding = "utf-8-bom"
	EncUTF16LE Encoding = "utf-16le"
	EncUTF16BE Encoding = "utf-16be"
	EncGBK     Encoding = "gbk"
)

var (
	ErrUnknownEncoding = errors.New("subtitle: unknown or implausible text encoding")
	ErrTooLarge        = errors.New("subtitle: content exceeds size limit")
	ErrEmpty           = errors.New("subtitle: empty content")
	ErrInvalidUTF8     = errors.New("subtitle: text is not valid UTF-8")
	ErrInvalidFormat   = errors.New("subtitle: not a recognizable subtitle format")
	ErrHTMLContent     = errors.New("subtitle: content looks like an HTML page, not a subtitle")
)

// Decode 自动检测编码并解码为 UTF-8 字符串（已去除 BOM）。
func Decode(data []byte) (text string, enc Encoding, err error) {
	if len(data) > MaxSubtitleBytes {
		return "", "", ErrTooLarge
	}
	if len(data) == 0 {
		return "", "", ErrEmpty
	}
	switch {
	case bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}):
		text, enc = string(data[3:]), EncUTF8BOM
		if !utf8.ValidString(text) {
			return "", "", ErrUnknownEncoding
		}
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}):
		text, enc = decodeUTF16(data[2:], false), EncUTF16LE
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		text, enc = decodeUTF16(data[2:], true), EncUTF16BE
	case utf8.Valid(data):
		text, enc = string(data), EncUTF8
		if bytes.IndexByte(data, 0) >= 0 { // 无 BOM 的 UTF-16：大量 NUL 字节
			if be, ok := guessUTF16(data); ok {
				text, enc = decodeUTF16(data, be), EncUTF16LE
				if be {
					enc = EncUTF16BE
				}
			}
		}
	default:
		dec, derr := simplifiedchinese.GB18030.NewDecoder().Bytes(data)
		if derr != nil {
			return "", "", ErrUnknownEncoding
		}
		text, enc = string(dec), EncGBK
	}
	if !plausible(text) {
		return "", "", ErrUnknownEncoding
	}
	return text, enc, nil
}

func guessUTF16(data []byte) (be bool, ok bool) {
	var even, odd int
	n := len(data) / 2 * 2
	for i := 0; i < n; i += 2 {
		if data[i] == 0 {
			even++
		}
		if data[i+1] == 0 {
			odd++
		}
	}
	pairs := n / 2
	if pairs == 0 {
		return false, false
	}
	switch {
	case even*10 >= pairs*3 && odd*20 < pairs:
		return true, true
	case odd*10 >= pairs*3 && even*20 < pairs:
		return false, true
	}
	return false, false
}

func decodeUTF16(b []byte, be bool) string {
	n := len(b) / 2
	u := make([]uint16, n)
	for i := 0; i < n; i++ {
		if be {
			u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
		} else {
			u[i] = uint16(b[2*i+1])<<8 | uint16(b[2*i])
		}
	}
	return string(utf16.Decode(u))
}

// plausible 检查解码结果中替换字符/控制字符占比（≤1%）。
func plausible(text string) bool {
	total, bad := 0, 0
	for _, r := range text {
		total++
		if r == utf8.RuneError || (r < 0x20 && r != '\n' && r != '\r' && r != '\t') {
			bad++
		}
	}
	return total > 0 && bad*100 <= total
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// Encode 将文本编码为 UTF-8（无 BOM），换行统一为 \n。
func Encode(text string) []byte {
	text = strings.TrimPrefix(text, "\uFEFF")
	return []byte(normalizeNewlines(text))
}

// ConvertToUTF8 将任意支持编码的字幕转换为 UTF-8（无 BOM、\n 换行），并返回原编码。
func ConvertToUTF8(data []byte) ([]byte, Encoding, error) {
	text, enc, err := Decode(data)
	if err != nil {
		return nil, "", err
	}
	return Encode(text), enc, nil
}

var (
	reSrtTime = regexp.MustCompile(`(?m)^\s*\d{1,2}:\d{2}:\d{2}[,.]\d{1,3}\s*-->\s*\d{1,2}:\d{2}:\d{2}[,.]\d{1,3}`)
	reVttTime = regexp.MustCompile(`(?m)^\s*(?:\d{1,2}:)?\d{2}:\d{2}\.\d{1,3}\s*-->\s*(?:\d{1,2}:)?\d{2}:\d{2}\.\d{1,3}`)
)

// detectFormat 返回 "srt" / "ass" / "vtt" / "unknown"，以及 cue 数量。
func detectFormat(text string) (string, int) {
	head := text
	if len(head) > 4096 {
		head = head[:4096]
	}
	lh := strings.ToLower(head)
	trimmed := strings.TrimSpace(lh)
	if strings.HasPrefix(trimmed, "webvtt") {
		return "vtt", len(reVttTime.FindAllStringIndex(text, -1))
	}
	if strings.Contains(lh, "[script info]") || strings.Contains(strings.ToLower(text), "[events]") {
		return "ass", strings.Count(text, "\nDialogue:") + boolInt(strings.HasPrefix(text, "Dialogue:"))
	}
	if n := len(reSrtTime.FindAllStringIndex(text, -1)); n > 0 {
		return "srt", n
	}
	if n := len(reVttTime.FindAllStringIndex(text, -1)); n > 0 {
		return "vtt", n
	}
	return "unknown", 0
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// PreviewResult 是字幕预览结果。
type PreviewResult struct {
	Encoding   Encoding
	Format     string // srt / ass / vtt / unknown
	Lines      []string
	TotalLines int
	Truncated  bool
	Cues       int
}

const (
	defaultPreviewLines = 200
	maxPreviewLineRunes = 2000
)

// Preview 解码并返回前 maxLines 行（<=0 时取 200）。
func Preview(data []byte, maxLines int) (*PreviewResult, error) {
	text, enc, err := Decode(data)
	if err != nil {
		return nil, err
	}
	if maxLines <= 0 {
		maxLines = defaultPreviewLines
	}
	text = normalizeNewlines(strings.TrimPrefix(text, "\uFEFF"))
	format, cues := detectFormat(text)
	all := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	res := &PreviewResult{Encoding: enc, Format: format, TotalLines: len(all), Cues: cues}
	if len(all) > maxLines {
		all = all[:maxLines]
		res.Truncated = true
	}
	for i, l := range all {
		if r := []rune(l); len(r) > maxPreviewLineRunes {
			all[i] = string(r[:maxPreviewLineRunes])
		}
	}
	res.Lines = all
	return res, nil
}

// Edit 校验用户提交的新字幕文本并返回 UTF-8（无 BOM、\n 换行）字节。
// original 为原文件内容，仅用于校验其大小在限制内，可为 nil。
func Edit(original []byte, newText string) ([]byte, error) {
	if len(original) > MaxSubtitleBytes {
		return nil, ErrTooLarge
	}
	if len(newText) > MaxSubtitleBytes {
		return nil, ErrTooLarge
	}
	if !utf8.ValidString(newText) {
		return nil, ErrInvalidUTF8
	}
	if strings.TrimSpace(strings.TrimPrefix(newText, "\uFEFF")) == "" {
		return nil, ErrEmpty
	}
	out := Encode(newText)
	if len(out) > MaxSubtitleBytes {
		return nil, ErrTooLarge
	}
	if !plausible(string(out)) {
		return nil, ErrUnknownEncoding
	}
	if f, _ := detectFormat(string(out)); f == "unknown" {
		return nil, ErrInvalidFormat
	}
	return out, nil
}

// ValidateDownloaded 校验在线下载的字幕：可解码、不是 HTML 错误页、具有字幕格式特征。
func ValidateDownloaded(data []byte) error {
	text, _, err := Decode(data)
	if err != nil {
		return err
	}
	head := strings.ToLower(strings.TrimSpace(text))
	if len(head) > 2048 {
		head = head[:2048]
	}
	if strings.HasPrefix(head, "<!doctype html") || strings.HasPrefix(head, "<html") ||
		strings.Contains(head, "<html") || strings.Contains(head, "<head>") || strings.Contains(head, "<body") {
		return ErrHTMLContent
	}
	if f, _ := detectFormat(normalizeNewlines(text)); f == "unknown" {
		return ErrInvalidFormat
	}
	return nil
}
