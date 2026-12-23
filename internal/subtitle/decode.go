package subtitle

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

// MaxSubtitleBytes 是字幕输入/输出的最大字节数（5 MiB）。
const MaxSubtitleBytes = 5 << 20

// Encoding 表示检测到的字幕文本编码。
type Encoding string

const (
	EncUTF8     Encoding = "utf-8"
	EncUTF8BOM  Encoding = "utf-8-bom"
	EncUTF16LE  Encoding = "utf-16le"
	EncUTF16BE  Encoding = "utf-16be"
	EncGBK      Encoding = "gbk"
	EncBig5     Encoding = "big5"
	EncShiftJIS Encoding = "shift-jis"
	EncEUCJP    Encoding = "euc-jp"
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
	case bytes.IndexByte(data, 0) >= 0:
		// 无 BOM 的 UTF-16（含 CJK 字符时 utf8.Valid(data) 为 false，因此必须先于 utf8.Valid 检测）。
		if be, ok := guessUTF16(data); ok {
			decoded := decodeUTF16(data, be)
			if plausible(decoded) {
				if be {
					return decoded, EncUTF16BE, nil
				}
				return decoded, EncUTF16LE, nil
			}
		}
		return "", "", ErrUnknownEncoding
	case utf8.Valid(data):
		text, enc = string(data), EncUTF8
	default:
		var ok bool
		text, enc, ok = decodeLegacyEastAsian(data)
		if !ok {
			return "", "", ErrUnknownEncoding
		}
	}
	if !plausible(text) {
		return "", "", ErrUnknownEncoding
	}
	return text, enc, nil
}

type legacyEncodingCandidate struct {
	enc    Encoding
	dec    encoding.Encoding
	prefer int // 优先级，越小越优先（同分时保持 GBK 优先）
}

var legacyEastAsianEncodings = []legacyEncodingCandidate{
	{enc: EncGBK, dec: simplifiedchinese.GB18030, prefer: 0},
	{enc: EncBig5, dec: traditionalchinese.Big5, prefer: 1},
	{enc: EncShiftJIS, dec: japanese.ShiftJIS, prefer: 2},
	{enc: EncEUCJP, dec: japanese.EUCJP, prefer: 3},
}

type legacyScoredDecoding struct {
	text     string
	enc      Encoding
	bad      int
	fullKana int
	halfKana int
	cjk      int
	subFmt   bool
	prefer   int
}

func decodeLegacyEastAsian(data []byte) (string, Encoding, bool) {
	var best *legacyScoredDecoding
	for _, cand := range legacyEastAsianEncodings {
		raw, err := cand.dec.NewDecoder().Bytes(data)
		if err != nil {
			continue
		}
		txt := string(raw)
		if !plausible(txt) {
			continue
		}
		bad, fullKana, halfKana, cjk := inspectDecodedRunes(txt)
		fmtName, _ := detectFormat(txt)
		cur := legacyScoredDecoding{
			text:     txt,
			enc:      cand.enc,
			bad:      bad,
			fullKana: fullKana,
			halfKana: halfKana,
			cjk:      cjk,
			subFmt:   fmtName != "unknown",
			prefer:   cand.prefer,
		}
		if best == nil || isBetterLegacyDecoding(cur, *best) {
			cp := cur
			best = &cp
		}
	}
	if best == nil {
		return "", "", false
	}
	return best.text, best.enc, true
}

func inspectDecodedRunes(text string) (bad, fullKana, halfKana, cjk int) {
	for _, r := range text {
		if r == utf8.RuneError || (r < 0x20 && r != '\n' && r != '\r' && r != '\t') {
			bad++
			continue
		}
		switch {
		case r >= 0xFF61 && r <= 0xFF9F:
			// 半角片假名：真实字幕极少出现，常为 GBK/Big5 被 Shift-JIS 误解的乱码特征。
			halfKana++
		case (r >= 0x3041 && r <= 0x3096) || (r >= 0x30A1 && r <= 0x30FA) || r == 0x30FC:
			fullKana++
		case unicode.Is(unicode.Han, r):
			cjk++
		}
	}
	return bad, fullKana, halfKana, cjk
}

func isBetterLegacyDecoding(a, b legacyScoredDecoding) bool {
	// 1. 明显更少的非法/替换字符优先（如 Shift-JIS/Big5 用 GB18030 硬解出现 U+FFFD）。
	if a.bad != b.bad {
		return a.bad < b.bad
	}
	// 2. 能识别出字幕时间轴/格式结构的优先。
	if a.subFmt != b.subFmt {
		return a.subFmt
	}
	// 3. 半角片假名（Shift-JIS 误解中文 GBK/Big5 的典型乱码）降权。
	if (a.halfKana == 0) != (b.halfKana == 0) {
		return a.halfKana == 0
	}
	if a.halfKana != b.halfKana {
		return a.halfKana < b.halfKana
	}
	// 4. 高密度全角假名（真实日文字幕特征：Shift-JIS / EUC-JP）在零半角乱码时优先于中文编码；
	//    同时兼容 EUC-JP 平假名与 GB18030 码位重合的情况。
	aIsJP := a.enc == EncShiftJIS || a.enc == EncEUCJP
	bIsJP := b.enc == EncShiftJIS || b.enc == EncEUCJP
	aLooksJP := aIsJP && a.fullKana >= 6 && a.fullKana*2 >= a.cjk
	bLooksJP := bIsJP && b.fullKana >= 6 && b.fullKana*2 >= b.cjk
	if aLooksJP && !bIsJP {
		return true
	}
	if bLooksJP && !aIsJP {
		return false
	}
	// 5. 其余情况按预设优先级（GBK > Big5 > Shift-JIS > EUC-JP），保证中文 GBK 字幕行为稳定。
	return a.prefer < b.prefer
}

func guessUTF16(data []byte) (be bool, ok bool) {
	if len(data) < 4 || len(data)%2 != 0 {
		return false, false
	}
	var evenNul, oddNul int
	var evenASCII, oddASCII int
	pairs := len(data) / 2
	for i := 0; i < len(data); i += 2 {
		b0, b1 := data[i], data[i+1]
		if b0 == 0 {
			evenNul++
			if isUTF16PrintableASCII(b1) {
				evenASCII++
			}
		}
		if b1 == 0 {
			oddNul++
			if isUTF16PrintableASCII(b0) {
				oddASCII++
			}
		}
	}
	switch {
	case evenNul*100 >= pairs*15 && oddNul*50 < pairs && evenASCII*2 >= evenNul && evenASCII >= 2:
		return true, true
	case oddNul*100 >= pairs*15 && evenNul*50 < pairs && oddASCII*2 >= oddNul && oddASCII >= 2:
		return false, true
	}
	return false, false
}

func isUTF16PrintableASCII(b byte) bool {
	return b == '\n' || b == '\r' || b == '\t' || (b >= 0x20 && b <= 0x7E)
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
