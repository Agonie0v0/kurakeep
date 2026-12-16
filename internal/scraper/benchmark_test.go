package scraper

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

// ---- deterministic in-memory provider used by the engine tests and the benchmark -----------------

type fakeEntry struct {
	ID      string
	Number  string
	Title   string
	Date    string
	Actors  []string
	Maker   string
	Genres  []string
	Summary string
	Cover   string
	Runtime int
	Score   float64
}

type fakeProvider struct {
	name  string
	mu    sync.Mutex
	db    []fakeEntry
	delay time.Duration
	fail  error // returned from Search when set
	calls int
	// detailFail makes GetMovie fail.
	detailFail error
}

func (f *fakeProvider) Name() string { return f.name }

func (f *fakeProvider) add(e fakeEntry) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if e.ID == "" {
		e.ID = strings.ToLower(metadata.NormalizeAlnum(e.Number))
	}
	f.db = append(f.db, e)
}

func (f *fakeProvider) Search(ctx context.Context, q providers.Query) ([]metadata.SearchCandidate, error) {
	f.mu.Lock()
	f.calls++
	fail, delay := f.fail, f.delay
	f.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if fail != nil {
		return nil, fail
	}
	var out []metadata.SearchCandidate
	seen := map[string]bool{}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, term := range q.Terms() {
		nt := metadata.NormalizeAlnum(term)
		if nt == "" {
			continue
		}
		for _, e := range f.db {
			ne := metadata.NormalizeAlnum(e.Number)
			// Emulates a sloppy site search: substring either way (SSIS-12 also returns SSIS-123).
			if (strings.Contains(ne, nt) || strings.Contains(nt, ne)) && !seen[e.ID] {
				seen[e.ID] = true
				out = append(out, metadata.SearchCandidate{ID: e.ID, Number: e.Number, Title: e.Title, Provider: f.name, ReleaseDate: e.Date, Actors: e.Actors, CoverURL: e.Cover, Score: e.Score})
			}
		}
	}
	return out, nil
}

func (f *fakeProvider) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.detailFail != nil {
		return nil, f.detailFail
	}
	for _, e := range f.db {
		if e.ID == id {
			return &metadata.Movie{
				ID: e.ID, Number: e.Number, Title: e.Title, Summary: e.Summary, Provider: f.name, Homepage: "https://" + strings.ToLower(f.name) + ".example/" + e.ID,
				Actors: slices.Clone(e.Actors), Maker: e.Maker, Genres: slices.Clone(e.Genres), ReleaseDate: e.Date, CoverURL: e.Cover, Runtime: e.Runtime, Score: e.Score,
			}, nil
		}
	}
	return nil, fmt.Errorf("%s %s: %w", f.name, id, metadata.ErrNotFound)
}

type zhTranslator struct {
	mu    sync.Mutex
	calls int
}

func (z *zhTranslator) Enabled() bool { return true }
func (z *zhTranslator) TranslateTitle(_ context.Context, text string, _ []string) (string, error) {
	z.mu.Lock()
	z.calls++
	z.mu.Unlock()
	return "【译】" + text, nil
}
func (z *zhTranslator) TranslateSummary(_ context.Context, text string, _ []string) (string, error) {
	return "【译】" + text, nil
}

// ---- Plan B 100-sample deterministic regression matrix ----------------------------------------------

const (
	outPass     = "pass"
	outNotFound = "notfound"
	outConflict = "conflict"
)

type benchCase struct {
	group     string
	file      string
	outcome   string
	canonical string // expected movie number for outPass
	part      int
	sub, unc  bool
}

type benchRig struct {
	fanza, javbus, mgs, fc2, unc *fakeProvider
	cases                        []benchCase
	nextActor                    int
}

func (r *benchRig) title(number string) string {
	return "新人女優デビュー作品完全保存版 " + strings.ReplaceAll(number, "-", "") + " 特別編"
}

func (r *benchRig) actors() []string {
	r.nextActor++
	return []string{fmt.Sprintf("女優%02d", r.nextActor%17), "共演者A"}
}

// addStandard registers a work on FANZA (product-id style id) and JAVBUS with consistent metadata.
func (r *benchRig) addStandard(number string) {
	t := r.title(number)
	acts := r.actors()
	r.fanza.add(fakeEntry{ID: metadata.ProductID(number), Number: number, Title: t, Date: "2021-03-05", Actors: acts, Maker: "エスワン", Genres: []string{"単体作品", "デビュー作品"}, Summary: "あらすじ " + number, Cover: "https://pics.example/" + number + "pl.jpg", Runtime: 120, Score: 4.5})
	r.javbus.add(fakeEntry{ID: number, Number: number, Title: t + "【特典付き】", Date: "2021-03-05", Actors: acts, Maker: "エスワン", Genres: []string{"単体作品", "高画質"}, Cover: "https://bus.example/" + number + ".jpg", Runtime: 120})
}

func (r *benchRig) add(group, file, outcome, canonical string) *benchCase {
	r.cases = append(r.cases, benchCase{group: group, file: file, outcome: outcome, canonical: canonical})
	return &r.cases[len(r.cases)-1]
}

func buildBenchRig() *benchRig {
	r := &benchRig{
		fanza: &fakeProvider{name: "FANZA"}, javbus: &fakeProvider{name: "JAVBUS"}, mgs: &fakeProvider{name: "MGS"},
		fc2: &fakeProvider{name: "FC2"}, unc: &fakeProvider{name: "UNCENSORED"},
	}

	// A. 40 standard catalogue codes
	prefixes := []string{"SSIS", "IPX", "ABP", "MIDE", "STARS", "JUQ", "MEYD", "CAWD", "FSDSS", "PRED"}
	nums := []int{1, 123, 456, 789}
	patterns := []string{"%s.mp4", "[www.site.com] %s 1080p.mkv", "%s_4K.mp4", "%s.WEB-DL.x265.mp4"}
	for i, p := range prefixes {
		for j, n := range nums {
			number := fmt.Sprintf("%s-%03d", p, n)
			r.addStandard(number)
			name := number
			if (i+j)%2 == 1 {
				name = strings.ToLower(number)
			}
			r.add("A-standard", fmt.Sprintf(patterns[(i+j)%len(patterns)], name), outPass, number)
		}
	}

	// B. 20 short / zero-pad / studio-prefix
	for _, n := range []string{"ABC-012", "XQZ-045", "GHI-099", "JKL-010"} {
		r.addStandard(n)
	}
	r.add("B-short", "ABC-12.mp4", outPass, "ABC-012")
	r.add("B-short", "XQZ-45.mkv", outPass, "XQZ-045")
	r.add("B-short", "GHI-99.mp4", outPass, "GHI-099")
	r.add("B-short", "JKL-0010.mp4", outPass, "JKL-010")
	for _, n := range []string{"SSIS-911", "SSIS-912", "SSIS-913"} {
		r.addStandard(n)
	}
	r.add("B-nohyphen", "ssis911.mp4", outPass, "SSIS-911")
	r.add("B-nohyphen", "SSIS912.mkv", outPass, "SSIS-912")
	r.add("B-nohyphen", "ssis_913.mp4", outPass, "SSIS-913")
	amateurs := []string{"200GANA-1234", "259LUXU-0987", "300MIUM-555", "261ARA-210"}
	for _, a := range amateurs {
		r.mgs.add(fakeEntry{ID: a, Number: a, Title: "素人ナンパ企画 " + strings.ReplaceAll(a, "-", ""), Date: "2022-02-02", Actors: []string{"素人さん"}, Maker: "プレステージ", Genres: []string{"素人"}, Cover: "https://mgs.example/" + a + ".jpg"})
		r.add("B-amateur", a+".mp4", outPass, a)
	}
	r.add("B-amateur", "GANA-1234.mp4", outPass, "GANA-1234") // studio prefix omitted
	for _, n := range []string{"FC2-PPV-1234567", "FC2-PPV-2345678", "FC2-PPV-3456789"} {
		r.fc2.add(fakeEntry{ID: strings.TrimPrefix(n, "FC2-PPV-"), Number: n, Title: "個人撮影 素人カップル " + n, Date: "2023-04-04", Actors: nil, Maker: "個人販売者", Genres: []string{"個人撮影"}})
	}
	r.add("B-fc2", "FC2-PPV-1234567.mp4", outPass, "FC2-PPV-1234567")
	r.add("B-fc2", "FC2PPV 2345678.mp4", outPass, "FC2-PPV-2345678")
	r.add("B-fc2", "fc2_ppv_3456789.mkv", outPass, "FC2-PPV-3456789")
	r.unc.add(fakeEntry{ID: "heyzo:0123", Number: "HEYZO-0123", Title: "無修正 美人妻の誘惑 第一話", Date: "2020-01-01", Actors: []string{"美人妻"}, Maker: "HEYZO", Genres: []string{"無修正"}})
	r.unc.add(fakeEntry{ID: "heyzo:0456", Number: "HEYZO-0456", Title: "無修正 温泉旅行の夜 第二話", Date: "2020-02-02", Actors: []string{"温泉妻"}, Maker: "HEYZO", Genres: []string{"無修正"}})
	r.add("B-uncensored", "HEYZO-0123.mp4", outPass, "HEYZO-0123")
	r.add("B-uncensored", "heyzo 456.mp4", outPass, "HEYZO-0456")
	for _, dc := range []string{"010120-001", "020220-002", "030320-003"} {
		r.unc.add(fakeEntry{ID: "1pondo:" + dc, Number: dc, Title: "一本道 美女の誘惑 " + dc, Date: "2020-01-01", Actors: []string{"一本道嬢"}, Maker: "一本道", Genres: []string{"無修正"}})
	}
	r.add("B-uncensored", "010120_001.mp4", outPass, "010120-001")
	r.add("B-uncensored", "1pondo-020220_002.mp4", outPass, "020220-002")
	r.add("B-uncensored", "carib-030320-003.mp4", outPass, "030320-003")

	// C. 15 multi-part & multi-language subtitle files
	for _, n := range []string{"SSIS-201", "SSIS-202", "SSIS-203", "SSIS-204", "SSIS-205", "IPX-210", "ABP-220", "STARS-230"} {
		r.addStandard(n)
	}
	r.mgs.add(fakeEntry{ID: "200GANA-1500", Number: "200GANA-1500", Title: "素人ナンパ企画 200GANA1500", Date: "2022-02-02", Actors: []string{"素人さん"}})
	c := func(file, canonical string, part int, sub, unc bool) {
		r.cases = append(r.cases, benchCase{group: "C-parts-subs", file: file, outcome: outPass, canonical: canonical, part: part, sub: sub, unc: unc})
	}
	c("SSIS-201-CD1.mp4", "SSIS-201", 1, false, false)
	c("SSIS-201-CD2.mp4", "SSIS-201", 2, false, false)
	c("SSIS-202-A.mp4", "SSIS-202", 1, false, false)
	c("SSIS-202-B.mp4", "SSIS-202", 2, false, false)
	c("SSIS-203-C.mp4", "SSIS-203", 0, true, false)
	c("SSIS-204-UC.mp4", "SSIS-204", 0, true, true)
	c("SSIS-205.zh.srt", "SSIS-205", 0, false, false)
	c("SSIS-205.chs.ass", "SSIS-205", 0, false, false)
	c("SSIS-201 4K 中字.mkv", "SSIS-201", 0, true, false)
	c("IPX-210-U.mp4", "IPX-210", 0, false, true)
	c("200GANA-1500-C.mp4", "200GANA-1500", 0, true, false)
	c("ABP-220 Part2.mp4", "ABP-220", 2, false, false)
	c("ABP-220 CD3.mp4", "ABP-220", 3, false, false)
	c("STARS-230-UC-CD2.mp4", "STARS-230", 2, true, true)
	c("STARS-230_chs.srt", "STARS-230", 0, false, false)

	// D. 15 similar codes & candidate conflicts
	for _, n := range []string{"SSIS-123x", "ABP-999", "MIDE-100", "STARS-123", "ABC-1234"} {
		n = strings.TrimSuffix(n, "x")
		if r.fanza.hasNumber(n) {
			continue
		}
		r.addStandard(n)
	}
	r.add("D-similar", "SSIS-12.mp4", outNotFound, "") // only SSIS-123 exists
	r.add("D-similar", "ABP-99.mp4", outNotFound, "")  // only ABP-999
	r.add("D-similar", "MIDE-10.mp4", outNotFound, "") // only MIDE-100
	r.add("D-similar", "STARS-1234.mp4", outNotFound, "")
	r.add("D-similar", "ABC-123.mp4", outNotFound, "")
	r.add("D-similar", "JUQ-1234.mp4", outNotFound, "") // only JUQ-123 exists
	conflictDate := []string{"SSIS-500", "SSIS-501", "SSIS-502"}
	for _, n := range conflictDate {
		t := r.title(n)
		r.fanza.add(fakeEntry{ID: metadata.ProductID(n), Number: n, Title: t, Date: "2021-01-01"})
		r.javbus.add(fakeEntry{ID: n, Number: n, Title: t, Date: "2018-05-05"})
		r.add("D-conflict-date", n+".mp4", outConflict, "")
	}
	for i, n := range []string{"IPX-510", "IPX-511", "IPX-512"} {
		r.fanza.add(fakeEntry{ID: metadata.ProductID(n), Number: n, Title: "新人女優デビュー作品完全保存版 別作品" + strings.Repeat("あ", i), Date: "2021-01-01"})
		r.javbus.add(fakeEntry{ID: n, Number: n, Title: "温泉旅行で出会った人妻との秘密の関係" + strings.Repeat("ん", i), Date: "2021-01-02"})
		r.add("D-conflict-title", n+".mp4", outConflict, "")
	}
	for _, n := range []string{"SSIS-600", "SSIS-601", "SSIS-602"} {
		r.fanza.add(fakeEntry{ID: metadata.ProductID(n), Number: n, Title: "新人女優デビュー作品完全保存版 初回盤 " + n, Date: "2021-01-01"})
		r.fanza.add(fakeEntry{ID: metadata.ProductID(n) + "r", Number: n, Title: "温泉旅行で出会った人妻との秘密の関係 リメイク " + n, Date: "2023-09-09"})
		r.javbus.add(fakeEntry{ID: n, Number: n, Title: "新人女優デビュー作品完全保存版 初回盤 " + n, Date: "2021-01-01"})
		r.add("D-ambiguous", n+".mp4", outConflict, "")
	}

	// E. 10 unmatched / noise files
	for _, f := range []string{"IMG_20230101_123456.mp4", "readme.txt", "holiday trip.mkv", "DSC01234.jpg", "movie.1080p.x264.mp4",
		"Screenshot 2023-01-01.png", "VID_20230101.mp4", "random clip.avi", "S01E02.mkv", "backup2023.zip"} {
		r.add("E-noise", f, outNotFound, "")
	}
	return r
}

func (f *fakeProvider) hasNumber(n string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.db {
		if e.Number == n {
			return true
		}
	}
	return false
}

func TestBenchmarkPlanB100(t *testing.T) {
	rig := buildBenchRig()
	if len(rig.cases) != 100 {
		t.Fatalf("matrix must contain exactly 100 samples, has %d", len(rig.cases))
	}
	tr := &zhTranslator{}
	eng, err := New(Config{
		ProviderPriority: []string{"FANZA", "MGS", "JAVBUS", "FC2", "UNCENSORED"},
		FastWinGrace:     50 * time.Millisecond,
		Translator:       tr,
		ActorAliasMap:    map[string]string{"共演者A": "共演者甲"},
		TagBlacklist:     []string{"高画質"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []*fakeProvider{rig.fanza, rig.javbus, rig.mgs, rig.fc2, rig.unc} {
		eng.Register(p)
	}

	var positives, passed, mismatches, badAutoPass, provenanceGaps int
	for _, c := range rig.cases {
		res, err := eng.ScrapeFilename(context.Background(), c.file, nil)
		autoPass := err == nil && res != nil && !res.Conflict
		switch c.outcome {
		case outPass:
			positives++
			if !autoPass {
				t.Logf("MISS   [%s] %-34s err=%v conflict=%v", c.group, c.file, err, res != nil && res.Conflict)
				continue
			}
			if res.Movie.Number != c.canonical {
				mismatches++
				t.Errorf("MISMATCH [%s] %s -> %s (want %s)", c.group, c.file, res.Movie.Number, c.canonical)
				continue
			}
			passed++
			id := res.Identity
			if id.Part != c.part || (c.sub && !id.HasChineseSub) || (c.unc && !id.IsUncensored) {
				t.Errorf("flags [%s] %s: %+v want part=%d sub=%v unc=%v", c.group, c.file, id, c.part, c.sub, c.unc)
			}
			if !hasProvenance(res.Movie) {
				provenanceGaps++
				t.Errorf("provenance gap [%s] %s: %+v", c.group, c.file, res.Movie.FieldTraces)
			}
		case outNotFound, outConflict:
			if autoPass {
				badAutoPass++
				t.Errorf("AUTO-PASS of %s case [%s] %s -> %s", c.outcome, c.group, c.file, res.Movie.Number)
				continue
			}
			if c.outcome == outConflict && !(res != nil && res.Conflict && res.ConflictReason != "") {
				t.Errorf("[%s] %s expected Conflict with reason, got err=%v res=%+v", c.group, c.file, err, res)
			}
			if c.outcome == outNotFound && !errors.Is(err, metadata.ErrNotFound) {
				t.Errorf("[%s] %s expected ErrNotFound, got %v", c.group, c.file, err)
			}
		}
	}
	coverage := float64(passed) / float64(positives)
	t.Logf("positives=%d passed=%d coverage=%.1f%% mismatches=%d bad-auto-passes=%d provenance-gaps=%d translator-calls=%d",
		positives, passed, coverage*100, mismatches, badAutoPass, provenanceGaps, tr.calls)
	if coverage < 0.80 {
		t.Errorf("positive auto-match coverage %.1f%% < 80%%", coverage*100)
	}
	if mismatches != 0 || badAutoPass != 0 || provenanceGaps != 0 {
		t.Errorf("mismatches=%d badAutoPass=%d provenanceGaps=%d, all must be 0", mismatches, badAutoPass, provenanceGaps)
	}
}

// hasProvenance asserts the "full field trace" contract on a merged movie.
func hasProvenance(m metadata.Movie) bool {
	if len(m.SourceIDs) == 0 || m.Provider == "" {
		return false
	}
	byField := map[string]metadata.FieldTrace{}
	for _, tr := range m.FieldTraces {
		byField[tr.Field] = tr
	}
	required := []string{"number", "title", "release_date"}
	if len(m.Actors) > 0 {
		required = append(required, "actors")
	}
	for _, f := range required {
		tr, ok := byField[f]
		if !ok || tr.Provider == "" || tr.Reason == "" {
			return false
		}
	}
	title := byField["title"]
	return title.OriginalValue != "" && title.TranslatedValue != "" && len(title.Candidates) >= 1 && m.OriginalTitle != "" && m.TranslatedTitle != "" && m.Title == m.TranslatedTitle
}

func TestBenchmarkGroupSizes(t *testing.T) {
	rig := buildBenchRig()
	counts := map[string]int{}
	for _, c := range rig.cases {
		counts[strings.SplitN(c.group, "-", 2)[0]]++
	}
	t.Logf("group sizes: %v", counts)
	if counts["A"] != 40 || counts["C"] != 15 || counts["D"] != 15 || counts["E"] != 10 || counts["B"] != 20 {
		t.Fatalf("matrix shape drifted from Plan B (40/20/15/15/10): %v", counts)
	}
}
