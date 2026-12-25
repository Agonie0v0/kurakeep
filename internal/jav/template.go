package jav

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

// Meta contains the metadata fields used for directory and filename template rendering.
type Meta struct {
	Number      string   `json:"number"`
	Title       string   `json:"title"`
	Actors      []string `json:"actors"`
	ReleaseDate string   `json:"release_date"`
	Year        string   `json:"year"`
	Studio      string   `json:"studio"`
	Maker       string   `json:"maker"`
	Label       string   `json:"label"`
	Series      string   `json:"series"`
	Suffix      string   `json:"suffix"`
	Resolution  string   `json:"resolution,omitempty"`
	Part        string   `json:"part"`
}

var (
	multiSpaceRe   = regexp.MustCompile(`\s+`)
	multiHyphenRe  = regexp.MustCompile(`-{2,}`)
	orphanHyphenRe = regexp.MustCompile(`\s+-\s+(?:-\s+)+`)
)

func sanitizeSegmentValue(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			b.WriteByte(' ')
			continue
		}
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(b.String(), " "))
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return strings.TrimRightFunc(string(runes[:maxLen]), unicode.IsSpace)
}

func formatActors(actors []string, cfg config.JavConfig) string {
	cleaned := make([]string, 0, len(actors))
	for _, a := range actors {
		if s := sanitizeSegmentValue(a); s != "" {
			cleaned = append(cleaned, s)
		}
	}
	if len(cleaned) == 0 {
		unknown := sanitizeSegmentValue(cfg.UnknownActorLabel)
		if unknown == "" {
			return "未知女优"
		}
		return unknown
	}
	if cfg.MaxActors > 0 && len(cleaned) > cfg.MaxActors {
		multi := sanitizeSegmentValue(cfg.MultiActorLabel)
		if multi == "" {
			return "多人"
		}
		return multi
	}
	return strings.Join(cleaned, ", ")
}

func cleanRenderedSegment(seg string) string {
	s := sanitizeSegmentValue(seg)
	s = orphanHyphenRe.ReplaceAllString(s, " - ")
	s = multiHyphenRe.ReplaceAllString(s, "-")
	s = multiSpaceRe.ReplaceAllString(s, " ")
	s = strings.Trim(s, " .-")
	s = strings.TrimSpace(s)
	if s == "." || s == ".." {
		return ""
	}
	return s
}

func applyTemplate(tpl string, meta Meta, cfg config.JavConfig) string {
	number := sanitizeSegmentValue(meta.Number)
	title := sanitizeSegmentValue(meta.Title)
	if cfg.MaxTitleLen > 0 {
		title = truncateRunes(title, cfg.MaxTitleLen)
	}
	actorStr := formatActors(meta.Actors, cfg)

	date := sanitizeSegmentValue(meta.ReleaseDate)
	if len(date) > 10 && date[4] == '-' && date[7] == '-' {
		date = date[:10]
	}
	year := sanitizeSegmentValue(meta.Year)
	if year == "" && len(date) >= 4 {
		year = date[:4]
	}

	maker := sanitizeSegmentValue(meta.Maker)
	studio := sanitizeSegmentValue(meta.Studio)
	if studio == "" {
		studio = maker
	}
	label := sanitizeSegmentValue(meta.Label)
	series := sanitizeSegmentValue(meta.Series)
	resolution := sanitizeSegmentValue(strings.ToUpper(strings.TrimSpace(meta.Resolution)))
	suffix := sanitizeSegmentValue(meta.Suffix)
	if resolution != "" && strings.Contains(tpl, "{resolution}") && suffix != "" {
		suffix = stripResolutionTokenFromSuffix(suffix, resolution)
	}
	part := sanitizeSegmentValue(meta.Part)

	replacer := strings.NewReplacer(
		"{number}", number,
		"{actor}", actorStr,
		"{actors}", actorStr,
		"{title}", title,
		"{year}", year,
		"{date}", date,
		"{studio}", studio,
		"{maker}", maker,
		"{label}", label,
		"{series}", series,
		"{resolution}", resolution,
		"{suffix}", suffix,
		"{part}", part,
	)
	return replacer.Replace(tpl)
}

func stripResolutionTokenFromSuffix(suffix, resolution string) string {
	trimmed := strings.TrimPrefix(strings.TrimSpace(suffix), "-")
	if trimmed == "" || resolution == "" {
		return suffix
	}
	parts := strings.Split(trimmed, "-")
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.EqualFold(strings.TrimSpace(p), resolution) {
			continue
		}
		if strings.TrimSpace(p) != "" {
			kept = append(kept, p)
		}
	}
	if len(kept) == 0 {
		return ""
	}
	return "-" + strings.Join(kept, "-")
}

// RenderDir renders a directory template into cleaned slash-delimited relative path segments.
func RenderDir(tpl string, meta Meta, cfg config.JavConfig) string {
	if strings.TrimSpace(tpl) == "" {
		tpl = cfg.DirTemplate
	}
	if strings.TrimSpace(tpl) == "" {
		tpl = "{actor}/{number} {title}"
	}

	parts := strings.Split(tpl, "/")
	out := make([]string, 0, len(parts))
	for _, rawSeg := range parts {
		rendered := applyTemplate(rawSeg, meta, cfg)
		cleaned := cleanRenderedSegment(rendered)
		if cleaned != "" {
			out = append(out, cleaned)
		}
	}
	if len(out) == 0 {
		if n := cleanRenderedSegment(meta.Number); n != "" {
			return n
		}
		return "unknown"
	}
	return strings.Join(out, "/")
}

// RenderFile renders a file template with sanitized stem and normalized extension.
func RenderFile(tpl string, meta Meta, ext string, cfg config.JavConfig) string {
	if strings.TrimSpace(tpl) == "" {
		tpl = cfg.FileTemplate
	}
	if strings.TrimSpace(tpl) == "" {
		tpl = "{number}{suffix}{part}"
	}

	tpl = strings.ReplaceAll(tpl, "/", " ")
	rendered := applyTemplate(tpl, meta, cfg)
	stem := cleanRenderedSegment(rendered)
	if stem == "" {
		stem = cleanRenderedSegment(meta.Number)
	}
	if stem == "" {
		stem = "video"
	}

	return stem + normalizeExt(ext)
}

// RenderSubtitleName renders the subtitle filename matching the target video file stem.
func RenderSubtitleName(fileStem string, sub SubtitleInfo, ext string) string {
	stem := cleanRenderedSegment(fileStem)
	if stem == "" {
		stem = "subtitle"
	}
	lang := strings.TrimSpace(sub.LangSuffix)
	if lang != "" && !strings.HasPrefix(lang, ".") {
		lang = "." + lang
	}
	lang = sanitizeSegmentValue(lang)
	return stem + lang + normalizeExt(ext)
}

func normalizeExt(ext string) string {
	e := strings.ToLower(strings.TrimSpace(ext))
	if e == "" {
		return ""
	}
	if !strings.HasPrefix(e, ".") {
		e = "." + e
	}
	return e
}
