package cover

import (
	"bytes"
	"encoding/xml"
	"errors"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/nfo"
)

const nfoXMLHeader = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

// CNMovieNFO describes metadata fields for generating an Emby/Jellyfin standard movie.nfo file.
type CNMovieNFO struct {
	Title         string
	OriginalTitle string
	Premiered     string
	DateAdded     string
	Tag           string
	HasPoster     bool
	HasFanart     bool
	ThumbFile     string
}

type xmlMovieNFO struct {
	XMLName       xml.Name        `xml:"movie"`
	Title         string          `xml:"title"`
	OriginalTitle string          `xml:"originaltitle,omitempty"`
	Premiered     string          `xml:"premiered,omitempty"`
	Year          string          `xml:"year,omitempty"`
	DateAdded     string          `xml:"dateadded,omitempty"`
	Tag           string          `xml:"tag,omitempty"`
	Thumb         string          `xml:"thumb,omitempty"`
	Fanart        *xmlMovieFanart `xml:"fanart,omitempty"`
}

type xmlMovieFanart struct {
	Thumb string `xml:"thumb"`
}

// RenderCNNFO renders CNMovieNFO into Emby/Jellyfin-compatible UTF-8 movie.nfo XML bytes.
func RenderCNNFO(meta CNMovieNFO) ([]byte, error) {
	title := sanitizeXMLText(meta.Title)
	origTitle := sanitizeXMLText(meta.OriginalTitle)
	if title == "" {
		title = origTitle
	}
	if title == "" {
		return nil, errors.New("NFO 缺少影片标题")
	}

	premiered := sanitizeXMLText(meta.Premiered)
	year := extractYearPrefix(premiered)
	dateAdded := sanitizeXMLText(meta.DateAdded)
	tag := sanitizeXMLText(meta.Tag)

	doc := xmlMovieNFO{
		Title:         title,
		OriginalTitle: origTitle,
		Premiered:     premiered,
		Year:          year,
		DateAdded:     dateAdded,
		Tag:           tag,
	}
	if thumb := sanitizeXMLText(meta.ThumbFile); thumb != "" {
		doc.Thumb = thumb
	} else if meta.HasPoster {
		doc.Thumb = "poster.jpg"
	}
	if meta.HasFanart {
		doc.Fanart = &xmlMovieFanart{Thumb: "fanart.jpg"}
	}

	body, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	buf.Grow(len(nfoXMLHeader) + len(body) + 1)
	buf.WriteString(nfoXMLHeader)
	buf.Write(body)
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

func extractYearPrefix(premiered string) string {
	if len(premiered) < 4 {
		return ""
	}
	for i := 0; i < 4; i++ {
		if premiered[i] < '0' || premiered[i] > '9' {
			return ""
		}
	}
	return premiered[:4]
}

// sanitizeXMLText trims whitespace and removes XML 1.0 illegal control runes.
func sanitizeXMLText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if r == 0x09 || r == 0x0A || r == 0x0D ||
			(r >= 0x20 && r <= 0xD7FF) ||
			(r >= 0xE000 && r <= 0xFFFD) ||
			(r >= 0x10000 && r <= 0x10FFFF) {
			return r
		}
		return -1
	}, s)
}

// RenderMovieNFO renders a full-featured nfo.Document (actors, genres, ratings, unknown nodes...) into
// Emby/Jellyfin/Kodi movie.nfo bytes. RenderCNNFO remains the lightweight renderer for CN media.
func RenderMovieNFO(doc *nfo.Document) ([]byte, error) {
	if doc == nil {
		return nil, errors.New("NFO 文档为空")
	}
	return nfo.Render(doc)
}

// MergeMovieNFO merges an existing movie.nfo (may be empty or unparsable, in which case incoming wins) with a freshly
// scraped document: user-locked fields, <lockdata>, <dateadded> and unknown XML nodes of the existing file are
// preserved. It returns the rendered XML bytes.
func MergeMovieNFO(existingXML []byte, incoming *nfo.Document, lockedFields []string) ([]byte, error) {
	if incoming == nil {
		return nil, errors.New("NFO 文档为空")
	}
	var existing *nfo.Document
	if len(bytes.TrimSpace(existingXML)) > 0 {
		if doc, err := nfo.Parse(existingXML); err == nil {
			existing = doc
		}
	}
	return nfo.Render(nfo.MergeLocked(existing, incoming, lockedFields))
}
