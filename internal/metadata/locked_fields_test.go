package metadata

import (
	"reflect"
	"testing"
)

func TestNormalizeLockedFieldAndFields(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"Title", "title"},
		{" plot ", "summary"},
		{"SUMMARY", "summary"},
		{"originaltitle", "original_title"},
		{"Original_Title", "original_title"},
		{"original-title", "original_title"},
		{"premiered", "release_date"},
		{"releasedate", "release_date"},
		{"release_date", "release_date"},
		{"set", "series"},
		{"series", "series"},
		{"studio", "maker"},
		{"maker", "maker"},
		{"num", "number"},
		{"number", "number"},
		{"tagline", "tagline"},
		{"actors", "actors"},
		{"actor", "actors"},
		{"genres", "genres"},
		{"tags", "tags"},
		{"director", "director"},
		{"label", "label"},
		{"score", "score"},
		{"rating", "score"},
		{"year", "year"},
		{"runtime", "runtime"},
		{"homepage", "homepage"},
		{"website", "homepage"},
		{"cover", "cover"},
		{"cover_url", "cover"},
		{"big_cover_url", "cover"},
		{"poster", "poster"},
		{"poster_url", "poster"},
		{"hd_poster_url", "poster"},
		{"thumb", "thumb"},
		{"thumb_url", "thumb"},
		{"big_thumb_url", "thumb"},
		{"extrafanart", "extra_fanart"},
		{"extra_fanart", "extra_fanart"},
		{"trailer", "trailer"},
		{"trailer_url", "trailer"},
		{"custom_x", "custom_x"},
	}
	for _, tc := range cases {
		if got := NormalizeLockedField(tc.in); got != tc.want {
			t.Errorf("NormalizeLockedField(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	gotSet := NormalizeLockedFields([]string{"", "PLOT", "originaltitle", "premiered", "set", "studio", "num", "website", "rating", "cover_url"})
	wantSet := map[string]bool{
		"summary":        true,
		"original_title": true,
		"release_date":   true,
		"series":         true,
		"maker":          true,
		"number":         true,
		"homepage":       true,
		"score":          true,
		"cover":          true,
	}
	if !reflect.DeepEqual(gotSet, wantSet) {
		t.Fatalf("NormalizeLockedFields = %#v, want %#v", gotSet, wantSet)
	}
	if empty := NormalizeLockedFields(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty map, got %#v", empty)
	}
}
