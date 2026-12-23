package subtitle

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// TextTranslator 定义纯文本翻译接口，使 internal/subtitle 保持零内部业务包依赖。
type TextTranslator interface {
	Translate(ctx context.Context, text string) (string, error)
}

const (
	TranslateModeNone      = ""
	TranslateModeZhHans    = "zh-Hans"
	TranslateModeZhHant    = "zh-Hant"
	TranslateModeBilingual = "bilingual"
)

const (
	defaultTranslateBatchSize = 20
	defaultTranslateMaxCues   = 3000
	maxBatchRunes             = 4000
)

// TranslateOptions 控制字幕翻译模式与分批参数。
type TranslateOptions struct {
	Mode      string // "zh-Hans" | "zh-Hant" | "bilingual"
	BatchSize int    // 默认 20
	MaxCues   int    // 默认 3000
}

var (
	reBatchTag    = regexp.MustCompile(`(?m)^[ \t]*\[#\s*(\d+)\s*\][ \t]?`)
	reASSOverride = regexp.MustCompile(`\{[^}]*\}`)
	reASSDrawing  = regexp.MustCompile(`(?i)\\p[1-9]`)
	rePureIndex   = regexp.MustCompile(`^\s*\d+\s*$`)
)

// TranslateSubtitle 解析 SRT / VTT / ASS 字幕，调用 tr 批量翻译对白文本并严格保留时间轴与格式，
// 返回 UTF-8 字幕字节与新的语言代码（如 "zh-Hans" / "zh-Hant" / "zh-Hans+ja"）。
func TranslateSubtitle(ctx context.Context, data []byte, tr TextTranslator, opts TranslateOptions) ([]byte, string, error) {
	if tr == nil {
		return nil, "", errors.New("subtitle: translator is nil")
	}
	mode := strings.TrimSpace(opts.Mode)
	if mode == TranslateModeNone {
		mode = TranslateModeZhHans
	}
	switch mode {
	case TranslateModeZhHans, TranslateModeZhHant, TranslateModeBilingual:
	default:
		return nil, "", fmt.Errorf("subtitle: unsupported translate mode %q", opts.Mode)
	}
	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = defaultTranslateBatchSize
	}
	maxCues := opts.MaxCues
	if maxCues <= 0 {
		maxCues = defaultTranslateMaxCues
	}

	text, _, err := Decode(data)
	if err != nil {
		return nil, "", err
	}
	text = normalizeNewlines(strings.TrimPrefix(text, "\uFEFF"))
	format, _ := detectFormat(text)
	switch format {
	case "srt", "vtt", "ass":
	default:
		return nil, "", ErrInvalidFormat
	}

	var (
		outText string
		cueSrcs []string
	)
	switch format {
	case "srt":
		outText, cueSrcs, err = translateLineBased(ctx, text, false, tr, mode, batchSize, maxCues)
	case "vtt":
		outText, cueSrcs, err = translateLineBased(ctx, text, true, tr, mode, batchSize, maxCues)
	case "ass":
		outText, cueSrcs, err = translateASS(ctx, text, tr, mode, batchSize, maxCues)
	}
	if err != nil {
		return nil, "", err
	}
	outBytes := Encode(outText)
	if len(outBytes) > MaxSubtitleBytes {
		return nil, "", ErrTooLarge
	}
	return outBytes, targetTranslatedLang(mode, cueSrcs), nil
}

type cueSpan struct {
	start int // lines 中对白文本起始行（含）
	end   int // lines 中对白文本结束行（不含）
	orig  string
}

func isCueHeaderStart(lines []string, i int, isVTT bool) bool {
	if i >= len(lines) {
		return false
	}
	if isTimeLine(lines[i], isVTT) {
		return true
	}
	if i+1 < len(lines) && isTimeLine(lines[i+1], isVTT) {
		if !isVTT {
			return rePureIndex.MatchString(lines[i])
		}
		return strings.TrimSpace(lines[i]) != ""
	}
	return false
}

func isTimeLine(line string, isVTT bool) bool {
	if isVTT {
		return reVttTime.MatchString(line) || reSrtTime.MatchString(line)
	}
	return reSrtTime.MatchString(line)
}

func translateLineBased(ctx context.Context, text string, isVTT bool, tr TextTranslator, mode string, batchSize, maxCues int) (string, []string, error) {
	hasTrailingNL := strings.HasSuffix(text, "\n")
	raw := strings.TrimSuffix(text, "\n")
	lines := strings.Split(raw, "\n")

	var spans []cueSpan
	i := 0
	for i < len(lines) {
		trim := strings.TrimSpace(lines[i])
		if isVTT && (strings.HasPrefix(trim, "NOTE") || strings.HasPrefix(trim, "STYLE") || strings.HasPrefix(trim, "REGION")) {
			i++
			for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
				i++
			}
			continue
		}
		if !isTimeLine(lines[i], isVTT) {
			i++
			continue
		}
		i++ // 跳过时间轴行
		textStart := i
		for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			if i > textStart && isCueHeaderStart(lines, i, isVTT) {
				break
			}
			i++
		}
		textEnd := i
		if textEnd <= textStart {
			continue
		}
		orig := strings.Join(lines[textStart:textEnd], "\n")
		if strings.TrimSpace(orig) == "" {
			continue
		}
		spans = append(spans, cueSpan{start: textStart, end: textEnd, orig: orig})
	}

	if len(spans) > maxCues {
		return "", nil, fmt.Errorf("subtitle: cue count %d exceeds limit %d", len(spans), maxCues)
	}
	if len(spans) == 0 {
		return text, nil, nil
	}

	inputs := make([]string, len(spans))
	for idx, sp := range spans {
		inputs[idx] = sp.orig
	}
	translated, err := translateInBatches(ctx, tr, inputs, batchSize)
	if err != nil {
		return "", nil, err
	}

	var outLines []string
	cursor := 0
	for idx, sp := range spans {
		outLines = append(outLines, lines[cursor:sp.start]...)
		trText := strings.TrimSpace(normalizeNewlines(translated[idx]))
		if trText == "" {
			trText = sp.orig
		}
		if mode == TranslateModeBilingual && trText != strings.TrimSpace(sp.orig) {
			outLines = append(outLines, strings.Split(trText, "\n")...)
			outLines = append(outLines, lines[sp.start:sp.end]...)
		} else {
			outLines = append(outLines, strings.Split(trText, "\n")...)
		}
		cursor = sp.end
	}
	outLines = append(outLines, lines[cursor:]...)
	res := strings.Join(outLines, "\n")
	if hasTrailingNL {
		res += "\n"
	}
	return res, inputs, nil
}

type assCue struct {
	lineIdx      int
	prefix       string // 含 "Dialogue: " 及前 textCol 个逗号字段
	leadingTags  string // 开头连续 {...} 样式标签
	core         string // 中间原始文本（含可能存在的内联标签与 \N）
	trailingTags string // 结尾连续 {...} 样式标签
	plain        string // 传给翻译器的纯文本（\N -> \n）
}

func splitASSLeadingTrailingTags(s string) (leading, core, trailing string) {
	rest := s
	for strings.HasPrefix(rest, "{") {
		end := strings.IndexByte(rest, '}')
		if end < 0 {
			break
		}
		leading += rest[:end+1]
		rest = rest[end+1:]
	}
	for strings.HasSuffix(rest, "}") {
		start := strings.LastIndexByte(rest, '{')
		if start < 0 {
			break
		}
		trailing = rest[start:] + trailing
		rest = rest[:start]
	}
	return leading, rest, trailing
}

func assToPlainText(core string) (string, bool) {
	if reASSDrawing.MatchString(core) {
		return "", false
	}
	s := reASSOverride.ReplaceAllString(core, "")
	s = strings.NewReplacer(`\N`, "\n", `\n`, "\n", `\h`, " ").Replace(s)
	if strings.TrimSpace(s) == "" {
		return "", false
	}
	return s, true
}

func parseASSEventsFormatTextCol(line string) (int, bool) {
	idx := strings.IndexByte(line, ':')
	if idx < 0 {
		return 0, false
	}
	if !strings.EqualFold(strings.TrimSpace(line[:idx]), "Format") {
		return 0, false
	}
	fields := strings.Split(line[idx+1:], ",")
	for i, f := range fields {
		if strings.EqualFold(strings.TrimSpace(f), "Text") {
			return i, true
		}
	}
	return 0, false
}

func translateASS(ctx context.Context, text string, tr TextTranslator, mode string, batchSize, maxCues int) (string, []string, error) {
	hasTrailingNL := strings.HasSuffix(text, "\n")
	raw := strings.TrimSuffix(text, "\n")
	lines := strings.Split(raw, "\n")

	inEvents := false
	textCol := 9 // 标准 ASS Dialogue 共有 10 列，前 9 个逗号后为 Text
	var cues []assCue

	for idx, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "[") && strings.HasSuffix(trim, "]") {
			inEvents = strings.EqualFold(trim, "[Events]")
			continue
		}
		if inEvents {
			if col, ok := parseASSEventsFormatTextCol(trim); ok {
				textCol = col
				continue
			}
		}
		low := strings.ToLower(trim)
		if !strings.HasPrefix(low, "dialogue:") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon < 0 {
			continue
		}
		afterColon := line[colon+1:]
		parts := strings.SplitN(afterColon, ",", textCol+1)
		if len(parts) < textCol+1 {
			continue
		}
		prefix := line[:colon+1] + strings.Join(parts[:textCol], ",") + ","
		rawText := parts[textCol]
		if reASSDrawing.MatchString(rawText) {
			continue
		}
		lead, core, trail := splitASSLeadingTrailingTags(rawText)
		plain, ok := assToPlainText(core)
		if !ok {
			continue
		}
		cues = append(cues, assCue{
			lineIdx:      idx,
			prefix:       prefix,
			leadingTags:  lead,
			core:         core,
			trailingTags: trail,
			plain:        plain,
		})
	}

	if len(cues) > maxCues {
		return "", nil, fmt.Errorf("subtitle: cue count %d exceeds limit %d", len(cues), maxCues)
	}
	if len(cues) == 0 {
		return text, nil, nil
	}

	inputs := make([]string, len(cues))
	for i, c := range cues {
		inputs[i] = c.plain
	}
	translated, err := translateInBatches(ctx, tr, inputs, batchSize)
	if err != nil {
		return "", nil, err
	}

	outLines := append([]string(nil), lines...)
	for i, c := range cues {
		trPlain := strings.TrimSpace(normalizeNewlines(translated[i]))
		if trPlain == "" {
			continue
		}
		trASS := strings.ReplaceAll(trPlain, "\n", `\N`)
		if mode == TranslateModeBilingual && trPlain != strings.TrimSpace(c.plain) {
			outLines[c.lineIdx] = c.prefix + c.leadingTags + trASS + `\N` + c.core + c.trailingTags
		} else {
			outLines[c.lineIdx] = c.prefix + c.leadingTags + trASS + c.trailingTags
		}
	}

	res := strings.Join(outLines, "\n")
	if hasTrailingNL {
		res += "\n"
	}
	return res, inputs, nil
}

func buildBatchPrompt(items []string) string {
	var b strings.Builder
	for i, s := range items {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "[#%d] %s", i+1, s)
	}
	return b.String()
}

func parseBatchResponse(resp string, expected int) ([]string, bool) {
	norm := normalizeNewlines(strings.TrimPrefix(resp, "\uFEFF"))
	locs := reBatchTag.FindAllStringSubmatchIndex(norm, -1)
	if len(locs) != expected {
		return nil, false
	}
	out := make([]string, expected)
	for i, loc := range locs {
		num, err := strconv.Atoi(norm[loc[2]:loc[3]])
		if err != nil || num != i+1 {
			return nil, false
		}
		valStart := loc[1]
		valEnd := len(norm)
		if i+1 < len(locs) {
			valEnd = locs[i+1][0]
		}
		val := strings.TrimSuffix(norm[valStart:valEnd], "\n")
		out[i] = strings.TrimSpace(val)
	}
	return out, true
}

func translateBatchRecursive(ctx context.Context, tr TextTranslator, items []string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	if len(items) == 1 {
		res, err := tr.Translate(ctx, items[0])
		if err != nil {
			return nil, err
		}
		return []string{strings.TrimSpace(normalizeNewlines(res))}, nil
	}
	prompt := buildBatchPrompt(items)
	resp, err := tr.Translate(ctx, prompt)
	if err != nil {
		return nil, err
	}
	if parsed, ok := parseBatchResponse(resp, len(items)); ok {
		return parsed, nil
	}
	// 编号被破坏或条目数不匹配时自动二分降级，最坏情况退化至逐条翻译，绝不丢行或错位。
	mid := len(items) / 2
	left, err := translateBatchRecursive(ctx, tr, items[:mid])
	if err != nil {
		return nil, err
	}
	right, err := translateBatchRecursive(ctx, tr, items[mid:])
	if err != nil {
		return nil, err
	}
	return append(left, right...), nil
}

func translateInBatches(ctx context.Context, tr TextTranslator, inputs []string, batchSize int) ([]string, error) {
	out := make([]string, 0, len(inputs))
	for i := 0; i < len(inputs); {
		end := i
		runes := 0
		for end < len(inputs) && end-i < batchSize {
			n := len([]rune(inputs[end])) + 8
			if end > i && runes+n > maxBatchRunes {
				break
			}
			runes += n
			end++
		}
		chunk, err := translateBatchRecursive(ctx, tr, inputs[i:end])
		if err != nil {
			return nil, err
		}
		out = append(out, chunk...)
		i = end
	}
	return out, nil
}

func detectCueSourceLang(cues []string) string {
	var kana, hangul, han, latin int
	for _, s := range cues {
		for _, r := range s {
			switch {
			case (r >= 0x3040 && r <= 0x309F) || (r >= 0x30A0 && r <= 0x30FF):
				kana++
			case r >= 0xAC00 && r <= 0xD7AF:
				hangul++
			case r >= 0x4E00 && r <= 0x9FFF:
				han++
			case (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z'):
				latin++
			}
		}
	}
	total := kana + hangul + han + latin
	if total == 0 {
		return ""
	}
	switch {
	case kana > 0 && kana*10 >= total:
		return "ja"
	case kana >= 5:
		return "ja"
	case hangul > 0 && hangul*10 >= total:
		return "ko"
	case latin > han && latin*2 >= total:
		return "en"
	case han > 0:
		return "zh"
	default:
		return ""
	}
}

func targetTranslatedLang(mode string, cues []string) string {
	switch mode {
	case TranslateModeZhHant:
		return "zh-Hant"
	case TranslateModeBilingual:
		src := detectCueSourceLang(cues)
		if src != "" && src != "zh" && src != "zh-Hans" {
			return "zh-Hans+" + src
		}
		return "zh-Hans"
	default:
		return "zh-Hans"
	}
}
