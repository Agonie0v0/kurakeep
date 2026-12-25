package merger

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

type fakeTr struct {
	enabled      bool
	err          error
	calls        int
	summaryCalls int
	actors       [][]string
}

func (f *fakeTr) Enabled() bool { return f.enabled }
func (f *fakeTr) TranslateTitle(_ context.Context, text string, actors []string) (string, error) {
	f.calls++
	f.actors = append(f.actors, actors)
	if f.err != nil {
		return "", f.err
	}
	return "ZH:" + text, nil
}
func (f *fakeTr) TranslateSummary(_ context.Context, text string, actors []string) (string, error) {
	f.calls++
	f.summaryCalls++
	if f.err != nil {
		return "", f.err
	}
	return "ZHS:" + text, nil
}

func src(provider string, m metadata.Movie) Source {
	m.Provider = provider
	return Source{Provider: provider, Movie: m}
}

func baseSources() []Source {
	return []Source{
		src("JAVBUS", metadata.Movie{ID: "SSIS-001", Number: "SSIS-001", Title: "新人NO.1STYLE 三上悠亜AVデビュー", Actors: []string{"三上悠亜", "Yua Mikami"}, Maker: "エスワン", ReleaseDate: "2021-01-01", Runtime: 120, Genres: []string{"美少女", "単体作品", "Blacklisted"}, CoverURL: "https://bus/c.jpg", Homepage: "https://bus/SSIS-001"}),
		src("FANZA", metadata.Movie{ID: "ssis00001", Number: "SSIS-001", Title: "新人NO.1STYLE 三上悠亜AVデビュー", Summary: "あらすじ", Actors: []string{"三上悠亜"}, ReleaseDate: "2021-01-05", BigCoverURL: "https://dmm/pl.jpg", HDPosterURL: "https://dmm/pl.jpg", ExtraFanart: []string{"https://dmm/1.jpg", "https://dmm/2.jpg"}, Genres: []string{"単体作品", "デビュー作品"}, Homepage: "https://dmm/ssis00001"}),
	}
}

func TestMergePriorityTracesAndAliases(t *testing.T) {
	cfg := Config{
		ProviderPriority: []string{"FANZA", "JAVBUS"},
		FieldPriorities:  map[string][]string{"runtime": {"JAVBUS", "FANZA"}, "actors": {"JAVBUS"}},
		ActorAliasMap:    map[string]string{"Yua Mikami": "三上悠亜"},
		TagAliasMap:      map[string]string{"単体作品": "单体作品"},
		TagBlacklist:     []string{"blacklisted"},
	}
	res := Merge(context.Background(), cfg, Input{Identity: metadata.NewIdentity("SSIS-001"), Sources: baseSources()})
	if res.Conflict {
		t.Fatalf("unexpected conflict: %s", res.ConflictReason)
	}
	m := res.Movie
	if m.Provider != "FANZA" || m.Number != "SSIS-001" || m.ID != "ssis00001" {
		t.Fatalf("identity: %+v", m)
	}
	if m.Maker != "エスワン" || m.Runtime != 120 {
		t.Fatalf("fallback fields: maker=%q runtime=%d", m.Maker, m.Runtime)
	}
	if m.BigCoverURL != "https://dmm/pl.jpg" || m.CoverURL != "https://bus/c.jpg" || m.HDPosterURL == "" {
		t.Fatalf("images: %+v", m)
	}
	if !slices.Equal(m.Actors, []string{"三上悠亜"}) {
		t.Fatalf("actors alias merge: %v", m.Actors)
	}
	if !slices.Equal(m.Genres, []string{"美少女", "单体作品", "デビュー作品"}) && !slices.Equal(m.Genres, []string{"单体作品", "デビュー作品", "美少女"}) {
		t.Fatalf("genres: %v", m.Genres)
	}
	if slices.Contains(m.Genres, "Blacklisted") {
		t.Fatalf("blacklist ignored: %v", m.Genres)
	}
	if len(m.ExtraFanart) != 2 || m.SourceIDs["FANZA"] != "ssis00001" || m.SourceIDs["JAVBUS"] != "SSIS-001" {
		t.Fatalf("fanart/source ids: %+v %+v", m.ExtraFanart, m.SourceIDs)
	}
	traces := map[string]metadata.FieldTrace{}
	for _, tr := range m.FieldTraces {
		traces[tr.Field] = tr
	}
	for _, f := range []string{"number", "title", "summary", "maker", "release_date", "runtime", "actors", "genres", "cover_url", "big_cover_url", "extra_fanart"} {
		if traces[f].Provider == "" {
			t.Errorf("missing provenance for %s", f)
		}
	}
	if traces["title"].Provider != "FANZA" || len(traces["title"].Candidates) != 2 {
		t.Errorf("title trace: %+v", traces["title"])
	}
	if traces["runtime"].Provider != "JAVBUS" {
		t.Errorf("runtime must follow FieldPriorities: %+v", traces["runtime"])
	}
	if traces["actors"].Provider != "JAVBUS" {
		t.Errorf("actors priority: %+v", traces["actors"])
	}
	if len(res.Used) != 2 {
		t.Errorf("used: %v", res.Used)
	}
}

func TestMergeDropsWrongNumberAndConflictsWhenNothingLeft(t *testing.T) {
	srcs := append(baseSources(), src("JAVDB", metadata.Movie{ID: "x", Number: "SSIS-123", Title: "Different work entirely here"}))
	res := Merge(context.Background(), Config{ProviderPriority: []string{"FANZA", "JAVBUS", "JAVDB"}}, Input{Identity: metadata.NewIdentity("SSIS-001"), Sources: srcs})
	if res.Conflict || !slices.Equal(res.Dropped, []string{"JAVDB"}) {
		t.Fatalf("dropped=%v conflict=%v", res.Dropped, res.Conflict)
	}
	res = Merge(context.Background(), Config{}, Input{Identity: metadata.NewIdentity("SSIS-12"), Sources: baseSources()})
	if !res.Conflict || !strings.Contains(res.ConflictReason, "no provider result matches") {
		t.Fatalf("expected conflict, got %+v", res)
	}
	if res = Merge(context.Background(), Config{}, Input{}); !res.Conflict {
		t.Fatal("empty input must conflict")
	}
}

func TestMergeConflictOnReleaseDateAndTitle(t *testing.T) {
	a := src("FANZA", metadata.Movie{Number: "ABC-123", Title: "完全に別のタイトルがここにあります", ReleaseDate: "2019-03-01"})
	b := src("JAVBUS", metadata.Movie{Number: "ABC-123", Title: "完全に別のタイトルがここにあります", ReleaseDate: "2022-07-01"})
	res := Merge(context.Background(), Config{ProviderPriority: []string{"FANZA", "JAVBUS"}}, Input{Identity: metadata.NewIdentity("ABC-123"), Sources: []Source{b, a}})
	if !res.Conflict || !strings.Contains(res.ConflictReason, "release date mismatch") {
		t.Fatalf("date conflict expected: %+v", res)
	}
	if res.Movie.Provider != "FANZA" || len(res.Movie.FieldTraces) != 0 {
		t.Fatalf("conflict must return unmerged top source: %+v", res.Movie)
	}

	a.Movie.ReleaseDate, b.Movie.ReleaseDate = "2020-01-01", "2020-01-03"
	b.Movie.Title = "まったく似ていない文字列とシナリオ"
	a.Movie.Title = "xyzxyzxyz 異なる作品名称テスト用"
	res = Merge(context.Background(), Config{ProviderPriority: []string{"FANZA", "JAVBUS"}}, Input{Identity: metadata.NewIdentity("ABC-123"), Sources: []Source{a, b}})
	if !res.Conflict || !strings.Contains(res.ConflictReason, "title mismatch") {
		t.Fatalf("title conflict expected: %+v", res)
	}

	// same number, titles in different scripts (zh vs jp) must not conflict.
	a.Movie.Title = "完全に別のタイトルがここにあります"
	b.Movie.Title = "这是完全不同语言的标题文字"
	res = Merge(context.Background(), Config{}, Input{Identity: metadata.NewIdentity("ABC-123"), Sources: []Source{a, b}})
	if res.Conflict {
		t.Fatalf("different script titles must not conflict: %s", res.ConflictReason)
	}
}

func TestMergeLockedFieldsPreserved(t *testing.T) {
	existing := &metadata.Movie{Title: "我的标题", Summary: "我的简介", Maker: "自定义厂商", Actors: []string{"用户演员"}, LockedFields: []string{"title"}}
	res := Merge(context.Background(), Config{LockedFields: []string{"summary", "actors", "maker"}}, Input{Identity: metadata.NewIdentity("SSIS-001"), Sources: baseSources(), Existing: existing})
	m := res.Movie
	if m.Title != "我的标题" || m.Summary != "我的简介" || m.Maker != "自定义厂商" || !slices.Equal(m.Actors, []string{"用户演员"}) {
		t.Fatalf("locked fields overwritten: %+v", m)
	}
	for _, f := range []string{"title", "summary", "actors", "maker"} {
		if !slices.Contains(m.LockedFields, f) {
			t.Errorf("LockedFields missing %s: %v", f, m.LockedFields)
		}
	}
	var lockedTrace int
	for _, tr := range m.FieldTraces {
		if tr.Locked {
			lockedTrace++
		}
	}
	if lockedTrace != 4 {
		t.Errorf("locked traces=%d want 4", lockedTrace)
	}
	if m.ReleaseDate == "" {
		t.Error("unlocked fields must still merge")
	}
}

func TestMergeTranslation(t *testing.T) {
	tr := &fakeTr{enabled: true}
	res := Merge(context.Background(), Config{Translator: tr, ProviderPriority: []string{"FANZA", "JAVBUS"}}, Input{Identity: metadata.NewIdentity("SSIS-001"), Sources: baseSources()})
	m := res.Movie
	if m.Title != "ZH:新人NO.1STYLE 三上悠亜AVデビュー" || m.TranslatedTitle != m.Title || m.OriginalTitle != "新人NO.1STYLE 三上悠亜AVデビュー" {
		t.Fatalf("title translation: %+v", m)
	}
	if m.Summary != "ZHS:あらすじ" || m.OriginalSummary != "あらすじ" {
		t.Fatalf("summary translation: %q / %q", m.Summary, m.OriginalSummary)
	}
	if len(tr.actors) == 0 || !slices.Contains(tr.actors[0], "三上悠亜") {
		t.Fatalf("actors not passed for protection: %v", tr.actors)
	}
	for _, trc := range m.FieldTraces {
		if trc.Field == "title" && (trc.OriginalValue == "" || trc.TranslatedValue == "") {
			t.Fatalf("title trace lacks original/translated: %+v", trc)
		}
	}

	failing := &fakeTr{enabled: true, err: errors.New("boom")}
	res = Merge(context.Background(), Config{Translator: failing}, Input{Identity: metadata.NewIdentity("SSIS-001"), Sources: baseSources()})
	if res.Movie.Title != res.Movie.OriginalTitle || res.Movie.TranslatedTitle != "" {
		t.Fatalf("failure must keep original: %+v", res.Movie)
	}
	if !strings.Contains(strings.Join(res.Movie.Warnings, "|"), "title translation failed") {
		t.Fatalf("warning missing: %v", res.Movie.Warnings)
	}

	off := &fakeTr{enabled: false}
	_ = Merge(context.Background(), Config{Translator: off}, Input{Identity: metadata.NewIdentity("SSIS-001"), Sources: baseSources()})
	if off.calls != 0 {
		t.Fatal("disabled translator must not be called")
	}
	// locked title is never translated
	tr2 := &fakeTr{enabled: true}
	_ = Merge(context.Background(), Config{Translator: tr2, LockedFields: []string{"title", "summary"}}, Input{Identity: metadata.NewIdentity("SSIS-001"), Sources: baseSources(), Existing: &metadata.Movie{Title: "x", Summary: "y"}})
	if tr2.calls != 0 {
		t.Fatalf("locked fields must skip translation, calls=%d", tr2.calls)
	}
}

func TestSimilarity(t *testing.T) {
	if Similarity("abcdef", "abcdef") != 1 || Similarity("abcdef", "uvwxyz") != 0 {
		t.Fatal("similarity bounds")
	}
	if s := Similarity("三上悠亜デビュー", "三上悠亜AVデビュー"); s < 0.5 {
		t.Fatalf("similar titles scored %.2f", s)
	}
	if len(LockableFields()) < 15 {
		t.Fatal("lockable fields")
	}
}

func TestMergeIndependentOriginalTitleAndAliases(t *testing.T) {
	srcs := []Source{
		src("FANZA", metadata.Movie{
			ID: "ssis00001", Number: "SSIS-001", Title: "FANZA Title", OriginalTitle: "FANZA Orig",
			Summary: "FANZA Summary", Genres: []string{"FanzaGenre"}, ReleaseDate: "2024-01-01",
			Homepage: "https://fanza/1",
		}),
		src("JAVBUS", metadata.Movie{
			ID: "SSIS-001", Number: "SSIS-001", Title: "JAVBUS Title", OriginalTitle: "JAVBUS Orig",
			Summary: "JAVBUS Summary", Genres: []string{"JavbusGenre"}, ReleaseDate: "2024-01-01",
			Homepage: "https://javbus/1",
		}),
		src("JAVDB", metadata.Movie{
			ID: "jdb1", Number: "SSIS-001", Title: "JAVDB Title", OriginalTitle: "JAVDB Orig",
			Summary: "JAVDB Summary", Genres: []string{"JavdbGenre1", "JavdbGenre2"}, ReleaseDate: "2024-01-01",
			Homepage: "https://javdb/1",
		}),
		src("AVBASE", metadata.Movie{
			ID: "av1", Number: "SSIS-001", Title: "AVBASE Title", OriginalTitle: "AVBASE Orig",
			Summary: "AVBASE Summary", Genres: []string{"AvbaseGenre"}, ReleaseDate: "2024-01-01",
			Homepage: "https://avbase/1",
		}),
	}
	cfg := Config{
		ProviderPriority: []string{"FANZA", "JAVDB", "JAVBUS", "AVBASE"},
		FieldPriorities: map[string][]string{
			"original_title": {"JAVBUS"},
			"genres":         {"JAVDB"},
			"plot":           {"AVBASE"},
		},
		Translator: &fakeTr{enabled: true},
	}
	res := Merge(context.Background(), cfg, Input{Identity: metadata.NewIdentity("SSIS-001"), Sources: srcs})
	if res.Conflict {
		t.Fatalf("unexpected conflict: %s", res.ConflictReason)
	}
	m := res.Movie
	if m.Title != "ZH:FANZA Orig" || m.TranslatedTitle != "ZH:FANZA Orig" {
		t.Fatalf("title should follow FANZA: %+v", m)
	}
	if m.OriginalTitle != "JAVBUS Orig" {
		t.Fatalf("original_title = %q, want JAVBUS Orig", m.OriginalTitle)
	}
	if m.Summary != "ZHS:AVBASE Summary" || m.OriginalSummary != "AVBASE Summary" {
		t.Fatalf("summary/plot alias ignored: %q / %q", m.Summary, m.OriginalSummary)
	}
	if len(m.Genres) < 2 || m.Genres[0] != "JavdbGenre1" || m.Genres[1] != "JavdbGenre2" {
		t.Fatalf("JAVDB genres should lead order: %v", m.Genres)
	}
	traces := map[string]metadata.FieldTrace{}
	for _, tr := range m.FieldTraces {
		traces[tr.Field] = tr
	}
	if traces["original_title"].Provider != "JAVBUS" || traces["original_title"].OriginalValue != "JAVBUS Orig" {
		t.Fatalf("original_title trace = %+v", traces["original_title"])
	}
	if traces["genres"].Provider != "JAVDB" {
		t.Fatalf("genres trace = %+v", traces["genres"])
	}
	if traces["summary"].Provider != "AVBASE" {
		t.Fatalf("summary trace = %+v", traces["summary"])
	}

	// Locked original_title is preserved independently from unlocked title.
	lockedRes := Merge(context.Background(), Config{
		ProviderPriority: []string{"FANZA", "JAVBUS"},
		FieldPriorities:  map[string][]string{"original_title": {"JAVBUS"}},
		LockedFields:     []string{"original_title"},
	}, Input{
		Identity: metadata.NewIdentity("SSIS-001"),
		Sources:  srcs[:2],
		Existing: &metadata.Movie{Title: "Old Title", OriginalTitle: "Locked Original"},
	})
	if lockedRes.Movie.OriginalTitle != "Locked Original" || lockedRes.Movie.Title != "FANZA Title" {
		t.Fatalf("locked original_title failed: %+v", lockedRes.Movie)
	}
}

func TestMergeLockedFieldAliases(t *testing.T) {
	tr := &fakeTr{enabled: true}
	existing := &metadata.Movie{
		Number:        "OLD-001",
		OriginalTitle: "Locked Orig Title",
		Summary:       "Locked Plot",
		ReleaseDate:   "2019-06-15",
		Series:        "Locked Set",
		Maker:         "Locked Studio",
		Runtime:       95,
		PosterURL:     "https://old.example.com/poster.jpg",
	}
	res := Merge(context.Background(), Config{
		Translator:   tr,
		LockedFields: []string{"plot", "originaltitle", "premiered", "set", "studio", "num", "runtime", "poster"},
	}, Input{
		Identity: metadata.NewIdentity("SSIS-001"),
		Sources:  baseSources(),
		Existing: existing,
	})
	m := res.Movie
	if m.Number != "OLD-001" || m.OriginalTitle != "Locked Orig Title" || m.Summary != "Locked Plot" ||
		m.ReleaseDate != "2019-06-15" || m.Series != "Locked Set" || m.Maker != "Locked Studio" ||
		m.Runtime != 95 || m.PosterURL != "https://old.example.com/poster.jpg" {
		t.Fatalf("locked field aliases were not preserved: %+v", m)
	}
	if tr.summaryCalls > 0 {
		t.Fatalf("locked plot must not trigger TranslateSummary, summaryCalls=%d", tr.summaryCalls)
	}
	// When only year is locked (not release_date), preserve existing 4-digit year prefix.
	resYear := Merge(context.Background(), Config{
		LockedFields: []string{"year"},
	}, Input{
		Identity: metadata.NewIdentity("SSIS-001"),
		Sources:  baseSources(),
		Existing: &metadata.Movie{ReleaseDate: "2018-01-02"},
	})
	if !strings.HasPrefix(resYear.Movie.ReleaseDate, "2018-") {
		t.Fatalf("locked year failed: release_date=%q", resYear.Movie.ReleaseDate)
	}
}

func TestMergeActorAvatarsPriorityAndAliases(t *testing.T) {
	srcs := []Source{
		src("JAVBUS", metadata.Movie{
			ID:          "SSIS-001",
			Number:      "SSIS-001",
			Title:       "新人NO.1STYLE 三上悠亜AVデビュー",
			Actors:      []string{"Yua Mikami", "河北彩花"},
			ReleaseDate: "2023-05-01",
			ActorAvatars: map[string]string{
				"Yua Mikami": "https://javbus.example/yua.jpg",
				"河北彩花":       "https://javbus.example/saika.jpg",
			},
		}),
		src("AVBASE", metadata.Movie{
			ID:          "ssis-001",
			Number:      "SSIS-001",
			Title:       "新人NO.1STYLE 三上悠亜AVデビュー",
			Actors:      []string{"三上悠亜", "橋本ありな"},
			ReleaseDate: "2023-05-01",
			ActorAvatars: map[string]string{
				"三上悠亜": "https://avbase.example/yua-high.jpg",
				"橋本ありな": "https://avbase.example/arina.jpg",
			},
		}),
	}
	cfg := Config{
		ProviderPriority: []string{"AVBASE", "JAVBUS"},
		ActorAliasMap:    map[string]string{"Yua Mikami": "三上悠亜"},
	}
	res := Merge(context.Background(), cfg, Input{
		Identity: metadata.NewIdentity("SSIS-001"),
		Sources:  srcs,
	})
	if res.Conflict {
		t.Fatalf("unexpected conflict: %s", res.ConflictReason)
	}
	got := res.Movie.ActorAvatars
	if len(got) != 3 {
		t.Fatalf("expected 3 merged actor avatars, got %+v", got)
	}
	// AVBASE has higher priority than JAVBUS so 三上悠亜 keeps AVBASE URL despite alias match from JAVBUS.
	if got["三上悠亜"] != "https://avbase.example/yua-high.jpg" {
		t.Fatalf("三上悠亜 = %q, want AVBASE URL", got["三上悠亜"])
	}
	// JAVBUS fills in 河北彩花 which AVBASE lacked.
	if got["河北彩花"] != "https://javbus.example/saika.jpg" {
		t.Fatalf("河北彩花 = %q, want JAVBUS fallback URL", got["河北彩花"])
	}
	if got["橋本ありな"] != "https://avbase.example/arina.jpg" {
		t.Fatalf("橋本ありな = %q, want AVBASE URL", got["橋本ありな"])
	}

	// When no source provides avatars, ActorAvatars remains nil.
	emptyRes := Merge(context.Background(), Config{}, Input{
		Identity: metadata.NewIdentity("SSIS-001"),
		Sources:  baseSources(),
	})
	if emptyRes.Movie.ActorAvatars != nil {
		t.Fatalf("expected nil ActorAvatars when sources have none, got %+v", emptyRes.Movie.ActorAvatars)
	}
}

func TestMergeFiltersKnownMaleActorsBeforeAndAfterAlias(t *testing.T) {
	srcs := []Source{
		src("AVBASE", metadata.Movie{
			ID:          "ssis-500",
			Number:      "SSIS-500",
			Title:       "SSIS-500 テスト",
			ReleaseDate: "2024-03-01",
			Actors:      []string{"白峰ミウ", "貞松大輔", "AliasToMale", "結城結弦"},
			ActorAvatars: map[string]string{
				"白峰ミウ":        "https://avbase.example/miu.jpg",
				"貞松大輔":        "https://avbase.example/sadamatsu.jpg",
				"AliasToMale": "https://avbase.example/alias-male.jpg",
			},
		}),
		src("JAVBUS", metadata.Movie{
			ID:          "SSIS-500",
			Number:      "SSIS-500",
			Title:       "SSIS-500 テスト",
			ReleaseDate: "2024-03-01",
			Actors:      []string{"白峰ミウ", "しみけん"},
			ActorAvatars: map[string]string{
				"しみけん": "https://javbus.example/shimiken.jpg",
			},
		}),
	}
	cfg := Config{
		ProviderPriority: []string{"AVBASE", "JAVBUS"},
		ActorAliasMap: map[string]string{
			"AliasToMale": "小田切ジュン",
		},
	}
	res := Merge(context.Background(), cfg, Input{
		Identity: metadata.NewIdentity("SSIS-500"),
		Sources:  srcs,
	})
	if res.Conflict {
		t.Fatalf("unexpected conflict: %s", res.ConflictReason)
	}
	if !slices.Equal(res.Movie.Actors, []string{"白峰ミウ"}) {
		t.Fatalf("expected only 白峰ミウ after male filtering, got %v", res.Movie.Actors)
	}
	if len(res.Movie.ActorAvatars) != 1 || res.Movie.ActorAvatars["白峰ミウ"] != "https://avbase.example/miu.jpg" {
		t.Fatalf("expected only 白峰ミウ in ActorAvatars, got %+v", res.Movie.ActorAvatars)
	}

	// If top-priority source only contains known male actors, fall back to next source's female actors.
	fallbackSrcs := []Source{
		src("AVBASE", metadata.Movie{
			ID:          "ssis-501",
			Number:      "SSIS-501",
			Title:       "SSIS-501 テスト",
			ReleaseDate: "2024-03-01",
			Actors:      []string{"貞松大輔", "吉村卓"},
		}),
		src("JAVBUS", metadata.Movie{
			ID:          "SSIS-501",
			Number:      "SSIS-501",
			Title:       "SSIS-501 テスト",
			ReleaseDate: "2024-03-01",
			Actors:      []string{"北野未奈", "北野翔"},
		}),
	}
	resFallback := Merge(context.Background(), Config{ProviderPriority: []string{"AVBASE", "JAVBUS"}}, Input{
		Identity: metadata.NewIdentity("SSIS-501"),
		Sources:  fallbackSrcs,
	})
	if !slices.Equal(resFallback.Movie.Actors, []string{"北野未奈"}) {
		t.Fatalf("expected fallback to JAVBUS female actor 北野未奈, got %v", resFallback.Movie.Actors)
	}
}

func TestMergeActorBlacklistBeforeAndAfterAlias(t *testing.T) {
	srcs := []Source{
		src("AVBASE", metadata.Movie{
			ID:          "ssis-600",
			Number:      "SSIS-600",
			Title:       "SSIS-600 Blacklist Test",
			ReleaseDate: "2024-04-01",
			Actors:      []string{"三上悠亜", "Ｂａｄ　Ａｃｔｏｒ", "RawBlocked", "AliasToBlocked"},
			ActorAvatars: map[string]string{
				"三上悠亜":           "https://avbase.example/yua.jpg",
				"Ｂａｄ　Ａｃｔｏｒ":      "https://avbase.example/bad.jpg",
				"RawBlocked":     "https://avbase.example/raw.jpg",
				"AliasToBlocked": "https://avbase.example/alias.jpg",
			},
		}),
	}
	cfg := Config{
		ProviderPriority: []string{"AVBASE"},
		ActorAliasMap: map[string]string{
			"RawBlocked":     "KeptIfNotBlockedBeforeAlias",
			"AliasToBlocked": "Target Blacklisted",
		},
		ActorBlacklist: []string{
			"bad actor",
			"rawblocked",
			"target-blacklisted",
		},
	}
	res := Merge(context.Background(), cfg, Input{
		Identity: metadata.NewIdentity("SSIS-600"),
		Sources:  srcs,
	})
	if res.Conflict {
		t.Fatalf("unexpected conflict: %s", res.ConflictReason)
	}
	if !slices.Equal(res.Movie.Actors, []string{"三上悠亜"}) {
		t.Fatalf("expected only 三上悠亜 after blacklist, got %v", res.Movie.Actors)
	}
	if len(res.Movie.ActorAvatars) != 1 || res.Movie.ActorAvatars["三上悠亜"] != "https://avbase.example/yua.jpg" {
		t.Fatalf("expected only 三上悠亜 in ActorAvatars, got %+v", res.Movie.ActorAvatars)
	}
}

func TestMergeActressCheckerCrossFilter(t *testing.T) {
	knownActresses := map[string]bool{
		"三上悠亜":  true,
		"白峰ミウ":  true,
		"流川莉央":  true,
	}
	checker := func(name string) bool {
		return knownActresses[name]
	}

	t.Run("genderless source drops unknown male co-star when at least one actress matches", func(t *testing.T) {
		for _, prov := range []string{"AVBASE", "MGS", "LOCAL_NFO", "avbase"} {
			res := Merge(context.Background(), Config{
				ProviderPriority: []string{prov},
				ActressChecker:   checker,
			}, Input{
				Identity: metadata.NewIdentity("SSIS-701"),
				Sources: []Source{
					src(prov, metadata.Movie{
						ID:          "ssis-701",
						Number:      "SSIS-701",
						Title:       "SSIS-701 Test",
						ReleaseDate: "2024-05-01",
						Actors:      []string{"三上悠亜", "新人冷門男優A", "白峰ミウ", "新人冷門男優B"},
					}),
				},
			})
			if !slices.Equal(res.Movie.Actors, []string{"三上悠亜", "白峰ミウ"}) {
				t.Fatalf("provider %s: Actors = %v, want [三上悠亜 白峰ミウ]", prov, res.Movie.Actors)
			}
		}
	})

	t.Run("genderless source keeps all actors when zero match checker", func(t *testing.T) {
		res := Merge(context.Background(), Config{
			ProviderPriority: []string{"AVBASE"},
			ActressChecker:   checker,
		}, Input{
			Identity: metadata.NewIdentity("SSIS-702"),
			Sources: []Source{
				src("AVBASE", metadata.Movie{
					ID:          "ssis-702",
					Number:      "SSIS-702",
					Title:       "SSIS-702 Rookie",
					ReleaseDate: "2024-05-02",
					Actors:      []string{"未知新人女优A", "未知新人女优B"},
				}),
			},
		})
		if !slices.Equal(res.Movie.Actors, []string{"未知新人女优A", "未知新人女优B"}) {
			t.Fatalf("expected conservative keep when 0 matched, got %v", res.Movie.Actors)
		}
	})

	t.Run("genderless source keeps single actor without filtering", func(t *testing.T) {
		res := Merge(context.Background(), Config{
			ProviderPriority: []string{"MGS"},
			ActressChecker:   checker,
		}, Input{
			Identity: metadata.NewIdentity("SSIS-703"),
			Sources: []Source{
				src("MGS", metadata.Movie{
					ID:          "ssis-703",
					Number:      "SSIS-703",
					Title:       "SSIS-703 Single",
					ReleaseDate: "2024-05-03",
					Actors:      []string{"未知新人女优C"},
				}),
			},
		})
		if !slices.Equal(res.Movie.Actors, []string{"未知新人女优C"}) {
			t.Fatalf("expected single actor preserved, got %v", res.Movie.Actors)
		}
	})

	t.Run("gendered or actress-only source like JAVBUS is not filtered by ActressChecker", func(t *testing.T) {
		res := Merge(context.Background(), Config{
			ProviderPriority: []string{"JAVBUS"},
			ActressChecker:   checker,
		}, Input{
			Identity: metadata.NewIdentity("SSIS-704"),
			Sources: []Source{
				src("JAVBUS", metadata.Movie{
					ID:          "SSIS-704",
					Number:      "SSIS-704",
					Title:       "SSIS-704 Javbus",
					ReleaseDate: "2024-05-04",
					Actors:      []string{"三上悠亜", "剛出道新人女優D"},
				}),
			},
		})
		if !slices.Equal(res.Movie.Actors, []string{"三上悠亜", "剛出道新人女優D"}) {
			t.Fatalf("JAVBUS must not be filtered by ActressChecker, got %v", res.Movie.Actors)
		}
	})
}
