package metadata

import "strings"

var lockedFieldAliases = map[string]string{
	"title":              "title",
	"translated_title":   "title",
	"originaltitle":      "original_title",
	"original_title":     "original_title",
	"original-title":     "original_title",
	"sorttitle":          "sorttitle",
	"sort_title":         "sorttitle",
	"plot":               "summary",
	"summary":            "summary",
	"translated_summary": "summary",
	"original_summary":   "summary",
	"outline":            "outline",
	"tagline":            "tagline",
	"premiered":          "release_date",
	"releasedate":        "release_date",
	"release_date":       "release_date",
	"release-date":       "release_date",
	"set":                "series",
	"series":             "series",
	"studio":             "maker",
	"maker":              "maker",
	"num":                "number",
	"number":             "number",
	"original_number":    "original_number",
	"originalnumber":     "original_number",
	"actors":             "actors",
	"actor":              "actors",
	"genres":             "genres",
	"genre":              "genres",
	"tags":               "tags",
	"tag":                "tags",
	"director":           "director",
	"label":              "label",
	"score":              "score",
	"rating":             "score",
	"ratings":            "ratings",
	"year":               "year",
	"runtime":            "runtime",
	"homepage":           "homepage",
	"website":            "homepage",
	"cover":              "cover",
	"cover_url":          "cover",
	"big_cover_url":      "cover",
	"poster":             "poster",
	"poster_url":         "poster",
	"hd_poster_url":      "poster",
	"thumb":              "thumb",
	"thumb_url":          "thumb",
	"big_thumb_url":      "thumb",
	"fanart":             "fanart",
	"extrafanart":        "extra_fanart",
	"extra_fanart":       "extra_fanart",
	"extra-fanart":       "extra_fanart",
	"trailer":            "trailer",
	"trailer_url":        "trailer",
	"id":                 "id",
	"votes":              "votes",
	"dateadded":          "dateadded",
	"date_added":         "dateadded",
	"uniqueids":          "uniqueids",
}

// NormalizeLockedField maps frontend/NFO/model field names to a canonical lock key.
func NormalizeLockedField(name string) string {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return ""
	}
	if canon, ok := lockedFieldAliases[key]; ok {
		return canon
	}
	return key
}

// NormalizeLockedFields normalizes a list of locked field names into a canonical set.
func NormalizeLockedFields(fields []string) map[string]bool {
	out := make(map[string]bool, len(fields))
	for _, f := range fields {
		if canon := NormalizeLockedField(f); canon != "" {
			out[canon] = true
		}
	}
	return out
}
