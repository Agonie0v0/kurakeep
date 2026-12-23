package subtitle

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

const maxZipEntries = 100

var (
	ErrInvalidZip      = errors.New("subtitle: invalid zip archive")
	ErrNoSubtitleInZip = errors.New("subtitle: no valid subtitle found in zip archive")
)

var archiveSubExts = map[string]bool{
	".srt": true,
	".ass": true,
	".ssa": true,
	".vtt": true,
}

// ExtractHint 提供从 ZIP 压缩包中挑选最佳字幕时的匹配线索。
type ExtractHint struct {
	Number string
	Part   int
	Langs  []string
}

// IsZipData 判断数据前缀是否为 ZIP 压缩包魔数。
func IsZipData(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	return (data[0] == 'P' && data[1] == 'K' && data[2] == 0x03 && data[3] == 0x04) ||
		(data[0] == 'P' && data[1] == 'K' && data[2] == 0x05 && data[3] == 0x06) ||
		(data[0] == 'P' && data[1] == 'K' && data[2] == 0x07 && data[3] == 0x08)
}

// decodeZipEntryName 兼容 Windows GBK 编码的 ZIP 条目名。
func decodeZipEntryName(name string) string {
	if utf8.ValidString(name) {
		return name
	}
	if dec, err := simplifiedchinese.GB18030.NewDecoder().String(name); err == nil && utf8.ValidString(dec) {
		return dec
	}
	return name
}

func isIgnoredZipPath(normPath string) bool {
	if normPath == "" || strings.HasSuffix(normPath, "/") {
		return true
	}
	parts := strings.Split(normPath, "/")
	for _, seg := range parts {
		if strings.EqualFold(seg, "__MACOSX") {
			return true
		}
	}
	base := parts[len(parts)-1]
	if base == "" || strings.HasPrefix(base, "._") || strings.EqualFold(base, ".DS_Store") {
		return true
	}
	return false
}

// inferLangFromPath 尝试从文件路径的目录段中识别语言（如 "简体/sub.srt"）。
func inferLangFromPath(normPath string) string {
	parts := strings.Split(normPath, "/")
	for i := len(parts) - 2; i >= 0; i-- {
		seg := strings.TrimSpace(parts[i])
		if seg == "" {
			continue
		}
		if c, _ := NormalizeLang(seg); c != "" {
			return c
		}
		_, lang, _, _, _ := stripTags(seg)
		if lang != "" {
			return lang
		}
		if c := detectLangInText(seg); c != "" {
			return c
		}
	}
	return ""
}

// detectLangInText 从自由文本（标题、目录名、标签）中识别常见字幕语言标记。
func detectLangInText(s string) string {
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	toks := map[string]bool{}
	parts := strings.FieldsFunc(low, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
	for i, tok := range parts {
		toks[tok] = true
		if i+1 < len(parts) {
			toks[tok+"-"+parts[i+1]] = true
		}
	}
	hasTok := func(list ...string) bool {
		for _, k := range list {
			if toks[k] {
				return true
			}
		}
		return false
	}
	hasHans := strings.Contains(low, "简体") || strings.Contains(low, "简中") || strings.Contains(low, "简日") ||
		strings.Contains(low, "简英") || strings.Contains(low, "简繁") ||
		hasTok("zh-cn", "zh-hans", "zh-sg", "chs", "zhs", "sc", "gb", "gbk", "gb2312", "gb18030", "hans")
	hasHant := strings.Contains(low, "繁体") || strings.Contains(low, "繁體") || strings.Contains(low, "繁中") ||
		strings.Contains(low, "繁日") || strings.Contains(low, "繁英") || strings.Contains(low, "简繁") ||
		hasTok("zh-tw", "zh-hk", "zh-mo", "zh-hant", "cht", "zht", "tc", "big5", "hant")
	hasZh := strings.Contains(low, "中文") || strings.Contains(low, "中字") || strings.Contains(low, "中日") ||
		strings.Contains(low, "中英") || hasTok("zh", "chi", "zho", "chinese")
	hasJa := strings.Contains(low, "日语") || strings.Contains(low, "日文") || strings.Contains(low, "日語") ||
		strings.Contains(low, "简日") || strings.Contains(low, "繁日") || strings.Contains(low, "中日") ||
		hasTok("ja", "jp", "jpn", "japanese", "ja-jp")
	hasEn := strings.Contains(low, "英语") || strings.Contains(low, "英文") || strings.Contains(low, "简英") ||
		strings.Contains(low, "繁英") || strings.Contains(low, "中英") || hasTok("en", "eng", "english", "en-us", "en-gb")
	hasKo := strings.Contains(low, "韩语") || strings.Contains(low, "韩文") || strings.Contains(low, "韓語") ||
		hasTok("ko", "kor", "korean", "ko-kr")

	var out []string
	add := func(c string) {
		for _, e := range out {
			if e == c {
				return
			}
		}
		out = append(out, c)
	}
	if hasHans {
		add("zh-Hans")
	}
	if hasHant {
		add("zh-Hant")
	}
	if !hasHans && !hasHant && hasZh {
		add("zh")
	}
	if hasJa {
		add("ja")
	}
	if hasEn {
		add("en")
	}
	if hasKo {
		add("ko")
	}
	return strings.Join(out, "+")
}

func scoreZipCandidate(normPath, base string, info Info, hint ExtractHint) float64 {
	var s float64
	// 1. 番号匹配
	if strings.TrimSpace(hint.Number) != "" {
		qk, _, _, qcoded := analyzeFile(hint.Number)
		if qcoded {
			ek, _, _, ecoded := analyzeFile(base)
			if !ecoded {
				ek, _, _, ecoded = analyzeFile(strings.ReplaceAll(normPath, "/", " "))
			}
			switch {
			case ecoded && ek == qk:
				s += 100
			case ecoded:
				s -= 100
			default:
				s += 10
			}
		}
	}

	// 2. 分段 Part 匹配
	part := info.Part
	if part == 0 {
		_, part, _, _ = analyzeFile(strings.ReplaceAll(normPath, "/", " "))
	}
	if hint.Part > 0 {
		if part > 0 {
			if part == hint.Part {
				s += 20
			} else {
				s -= 40
			}
		}
	} else if part > 1 {
		// 未指定分段时，完整字幕或 CD1 优先于 CD2/CD3 等后续分段
		s -= 10
	}

	// 3. 期望语言匹配（默认 简中 > 繁中 > 中文 > 日 > 英）
	lang := info.Lang
	if lang == "" {
		lang = inferLangFromPath(normPath)
	}
	prefer := (Query{Langs: hint.Langs}).wantedLangs()
	if len(prefer) == 0 {
		prefer = []string{"zh-Hans", "zh-Hant", "zh", "ja", "en"}
	}
	best := -1
	for _, l := range strings.Split(lang, "+") {
		for i, p := range prefer {
			if l != "" && langMatches(l, p) && (best < 0 || i < best) {
				best = i
			}
		}
	}
	if best >= 0 {
		s += 30 - 5*float64(best)
	}

	// 4. 格式偏好：.srt / .ass > .ssa > .vtt
	switch info.Ext {
	case ".srt", ".ass":
		s += 6
	case ".ssa":
		s += 5
	case ".vtt":
		s += 2
	}

	return s
}

type zipCandidate struct {
	file     *zip.File
	normPath string
	base     string
	depth    int
	score    float64
}

// ExtractBestFromZip 从 ZIP 字节中安全提取评分最高且通过 ValidateDownloaded 的字幕文件。
// 限制最多检查 100 个压缩包条目，且单文件与累计读取字节数均不超过 MaxSubtitleBytes（防 Zip Bomb）。
func ExtractBestFromZip(data []byte, hint ExtractHint) ([]byte, string, error) {
	if len(data) == 0 {
		return nil, "", ErrEmpty
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrInvalidZip, err)
	}

	var (
		cands    []zipCandidate
		sawLarge bool
	)
	limit := len(zr.File)
	if limit > maxZipEntries {
		limit = maxZipEntries
	}
	for i := 0; i < limit; i++ {
		f := zr.File[i]
		if f.FileInfo().IsDir() {
			continue
		}
		decoded := decodeZipEntryName(f.Name)
		norm := strings.TrimPrefix(strings.ReplaceAll(decoded, `\`, "/"), "/")
		if isIgnoredZipPath(norm) {
			continue
		}
		base := baseName(norm)
		ext := extOf(base)
		if !archiveSubExts[ext] {
			continue
		}
		if f.UncompressedSize64 > uint64(MaxSubtitleBytes) {
			sawLarge = true
			continue
		}
		info := ParseSubtitleFile(base)
		score := scoreZipCandidate(norm, base, info, hint)
		cands = append(cands, zipCandidate{
			file:     f,
			normPath: norm,
			base:     base,
			depth:    strings.Count(norm, "/"),
			score:    score,
		})
	}

	if len(cands) == 0 {
		if sawLarge {
			return nil, "", ErrTooLarge
		}
		return nil, "", ErrNoSubtitleInZip
	}

	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.depth != b.depth {
			return a.depth < b.depth
		}
		return a.normPath < b.normPath
	})

	var (
		totalRead int64
		lastErr   error
	)
	for _, c := range cands {
		remaining := int64(MaxSubtitleBytes) - totalRead
		if remaining <= 0 {
			return nil, "", ErrTooLarge
		}
		rc, oerr := c.file.Open()
		if oerr != nil {
			lastErr = oerr
			continue
		}
		content, rerr := io.ReadAll(io.LimitReader(rc, remaining+1))
		_ = rc.Close()
		if rerr != nil {
			lastErr = rerr
			continue
		}
		if int64(len(content)) > remaining {
			sawLarge = true
			return nil, "", ErrTooLarge
		}
		totalRead += int64(len(content))
		if verr := ValidateDownloaded(content); verr != nil {
			lastErr = verr
			continue
		}
		return content, c.base, nil
	}

	if sawLarge {
		return nil, "", ErrTooLarge
	}
	if lastErr != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrNoSubtitleInZip, lastErr)
	}
	return nil, "", ErrNoSubtitleInZip
}
