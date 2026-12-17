package metadata

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestErrNotFound(t *testing.T) {
	if !errors.Is(ErrNotFound, ErrNotFound) || ErrNotFound.Error() != "metadata: movie not found" {
		t.Fatalf("unexpected ErrNotFound: %v", ErrNotFound)
	}
}

func TestNormalizeAndCanonicalAlnum(t *testing.T) {
	cases := []struct{ in, norm, canon string }{
		{"ssis-001", "SSIS001", "SSIS1"},
		{"SSIS-0001", "SSIS0001", "SSIS1"},
		{"FC2-PPV-1234567", "FC2PPV1234567", "FC21234567"},
		{"FC2-1234567", "FC21234567", "FC21234567"},
		{"200GANA-1234", "200GANA1234", "GANA1234"},
		{"259LUXU-0987", "259LUXU0987", "LUXU987"},
		{"010120_001", "010120001", "010120001"},
		{"ABC-000", "ABC000", "ABC0"},
		{"", "", ""},
	}
	for _, tc := range cases {
		if got := NormalizeAlnum(tc.in); got != tc.norm {
			t.Errorf("NormalizeAlnum(%q)=%q want %q", tc.in, got, tc.norm)
		}
		if got := CanonicalAlnum(tc.in); got != tc.canon {
			t.Errorf("CanonicalAlnum(%q)=%q want %q", tc.in, got, tc.canon)
		}
	}
}

func TestNumberMatchTier(t *testing.T) {
	cases := []struct {
		cand, target string
		want         int
	}{
		{"SSIS-001", "ssis-001", 3},
		{"SSIS001", "SSIS-001", 2},
		{"ABC-012", "ABC-12", 2},
		{"ABC-00012", "ABC-12", 2},
		{"FC2-PPV-1234567", "FC2-1234567", 2},
		{"GANA-1234", "200GANA-1234", 2},
		{"SSIS-123", "SSIS-12", 1},
		{"SSIS-0010", "SSIS-001", 1},
		{"ABP-999", "SSIS-12", 0},
		{"", "SSIS-001", 0},
	}
	for _, tc := range cases {
		if got := NumberMatchTier(tc.cand, tc.target); got != tc.want {
			t.Errorf("NumberMatchTier(%q,%q)=%d want %d", tc.cand, tc.target, got, tc.want)
		}
	}
	if !SameNumber("SSIS001", "SSIS-001") || SameNumber("SSIS-123", "SSIS-12") {
		t.Fatal("SameNumber boundary wrong")
	}
}

func TestExtractQueryAliases(t *testing.T) {
	check := func(in string, want ...string) {
		t.Helper()
		got := ExtractQueryAliases(in)
		for _, w := range want {
			if !slices.Contains(got, w) {
				t.Errorf("ExtractQueryAliases(%q)=%v missing %q", in, got, w)
			}
		}
		if len(got) == 0 || got[0] != in {
			t.Errorf("ExtractQueryAliases(%q)=%v must start with the original", in, got)
		}
	}
	check("200GANA-1234", "200GANA-1234", "GANA-1234")
	check("ABC-12", "ABC-12", "ABC-012")
	check("FC2-PPV-1234567", "FC2-PPV-1234567", "FC2-1234567", "1234567")
	check("HEYZO-0123", "HEYZO-0123")
	check("010120_001", "010120-001")
	if got := ExtractQueryAliases("   "); got != nil {
		t.Errorf("blank should give nil, got %v", got)
	}
	if got := ExtractQueryAliases("weird text"); len(got) != 1 {
		t.Errorf("unknown shape should return itself only, got %v", got)
	}
}

func TestCanonicalNumberAndProductID(t *testing.T) {
	cases := map[string]string{
		"ssis001":         "SSIS-001",
		"ABC-12":          "ABC-012",
		"fc2 1234567":     "FC2-PPV-1234567",
		"200gana1234":     "200GANA-1234",
		"010120_001":      "010120-001",
		"heyzo-123":       "HEYZO-0123",
		"SSIS-00001":      "SSIS-001",
		"n1234":           "n1234",
		"not a number...": "NOT A NUMBER...",
	}
	for in, want := range cases {
		if got := CanonicalNumber(in); got != want {
			t.Errorf("CanonicalNumber(%q)=%q want %q", in, got, want)
		}
	}
	if got := ProductID("SSIS-001"); got != "ssis00001" {
		t.Errorf("ProductID=%q", got)
	}
}

func TestParseIdentity(t *testing.T) {
	type exp struct {
		file      string
		canonical string
		sub, unc  bool
		part      int
		res       string
	}
	cases := []exp{
		{file: "SSIS-001.mp4", canonical: "SSIS-001"},
		{file: "[www.site.com] ssis-001-C.mkv", canonical: "SSIS-001", sub: true},
		{file: "SSIS-001-UC.mp4", canonical: "SSIS-001", sub: true, unc: true},
		{file: "SSIS-001-CD2.mp4", canonical: "SSIS-001", part: 2},
		{file: "SSIS-001-A.mp4", canonical: "SSIS-001", part: 1},
		{file: "200GANA-1234.mp4", canonical: "200GANA-1234"},
		{file: "FC2-PPV-1234567.mp4", canonical: "FC2-PPV-1234567"},
		{file: "FC2PPV 1234567 1080p.mp4", canonical: "FC2-PPV-1234567", res: "1080p"},
		{file: "010120_001.mp4", canonical: "010120-001"},
		{file: "1pondo-010120_001.mp4", canonical: "010120-001"},
		{file: "HEYZO-0123.mp4", canonical: "HEYZO-0123"},
		{file: "ABC-12.mp4", canonical: "ABC-012"},
		{file: "SSIS-001 4K 中字.mp4", canonical: "SSIS-001", sub: true, res: "4k"},
		{file: "ssis001.zh.srt", canonical: "SSIS-001"},
	}
	for _, tc := range cases {
		id := ParseIdentity(tc.file)
		if id.Canonical != tc.canonical {
			t.Errorf("%q canonical=%q want %q (%+v)", tc.file, id.Canonical, tc.canonical, id)
			continue
		}
		if id.HasChineseSub != tc.sub || id.IsUncensored != tc.unc || id.Part != tc.part || id.ResolutionTag != tc.res {
			t.Errorf("%q flags=%+v want sub=%v unc=%v part=%d res=%q", tc.file, id, tc.sub, tc.unc, tc.part, tc.res)
		}
		if len(id.QueryAliases) == 0 || id.QueryAliases[0] != id.Canonical {
			t.Errorf("%q aliases=%v", tc.file, id.QueryAliases)
		}
	}
	id := ParseIdentity("200GANA-1234.mp4")
	if !slices.Contains(id.QueryAliases, "GANA-1234") || !slices.Contains(id.QueryAliases, "200GANA-1234") {
		t.Errorf("amateur aliases=%v", id.QueryAliases)
	}
}

func TestParseIdentityNoise(t *testing.T) {
	noise := []string{
		"IMG_20230101_123456.mp4", "DSC01234.jpg", "VID_20230101.mp4", "movie.1080p.x264.mp4",
		"Screenshot 2023-01-01 at 10.00.00.png", "holiday trip.mkv", "S01E02.mkv", "readme.txt",
		"H264-AAC.mp4", "backup2023.zip", "20230101_123456.mp4", "random clip.avi", "",
	}
	for _, n := range noise {
		if id := ParseIdentity(n); id.Canonical != "" {
			t.Errorf("noise %q yielded identity %+v", n, id)
		}
	}
}

func TestNewIdentityAndBestTier(t *testing.T) {
	id := NewIdentity("200GANA-1234")
	if id.Canonical != "200GANA-1234" || id.Original != "200GANA-1234" || id.Confidence != "high" {
		t.Fatalf("%+v", id)
	}
	if BestTier("GANA-1234", id) < 2 {
		t.Fatal("alias should match")
	}
	if BestTier("GANA-12345", id) >= 2 {
		t.Fatal("different number must not match")
	}
	if NewIdentity("  ").Canonical != "" {
		t.Fatal("empty identity expected")
	}
}

func TestMovieJSONCompat(t *testing.T) {
	m := Movie{ID: "1", Number: "SSIS-001", Title: "t", Provider: "FANZA", Actors: []string{"a"}, ReleaseDate: "2023-01-01"}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	_ = json.Unmarshal(b, &raw)
	for _, k := range []string{"id", "number", "title", "summary", "provider", "homepage", "director", "actors",
		"thumb_url", "big_thumb_url", "cover_url", "big_cover_url", "maker", "label", "series", "genres", "score", "runtime", "release_date"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("legacy key %q missing", k)
		}
	}
	full := Movie{OriginalNumber: "x", OriginalTitle: "x", TranslatedTitle: "x", OriginalSummary: "x", TranslatedSummary: "x",
		Tags: []string{"x"}, PosterURL: "x", HDPosterURL: "x", ExtraFanart: []string{"x"}, TrailerURL: "x",
		SourceIDs: map[string]string{"a": "b"}, FieldTraces: []FieldTrace{{Field: "title"}}, LockedFields: []string{"title"}, Warnings: []string{"w"}}
	b, _ = json.Marshal(full)
	s := string(b)
	for _, k := range []string{"original_number", "original_title", "translated_title", "original_summary", "translated_summary",
		"tags", "poster_url", "hd_poster_url", "extra_fanart", "trailer_url", "source_ids", "field_traces", "locked_fields", "warnings"} {
		if !strings.Contains(s, `"`+k+`"`) {
			t.Errorf("extended metadata key %q missing", k)
		}
	}
	// Legacy payload decodes cleanly.
	var legacy Movie
	if err := json.Unmarshal([]byte(`{"id":"a","number":"N","title":"T","big_cover_url":"u","runtime":5}`), &legacy); err != nil || legacy.BigCoverURL != "u" || legacy.Runtime != 5 {
		t.Fatalf("legacy decode: %+v %v", legacy, err)
	}
	sr := ScrapeResult{Conflict: true, ConflictReason: "r"}
	b, _ = json.Marshal(sr)
	for _, k := range []string{`"movie"`, `"candidates"`, `"conflict"`, `"conflict_reason"`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("ScrapeResult key %s missing", k)
		}
	}
}

func TestCandidateMovieConversion(t *testing.T) {
	c := SearchCandidate{ID: "1", Number: "A-1", Title: "T", Provider: "P", CoverURL: "c", Actors: []string{"x"}}
	m := c.ToMovie()
	if m.ThumbURL != "c" || m.CoverURL != "c" || len(m.Actors) != 1 {
		t.Fatalf("%+v", m)
	}
	back := m.ToCandidate()
	if back.ID != "1" || back.Provider != "P" {
		t.Fatalf("%+v", back)
	}
}
