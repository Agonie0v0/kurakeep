package nfo

import (
	"reflect"
	"strings"
	"testing"
)

func fullDoc() *Document {
	return &Document{
		Title: "Title A", OriginalTitle: "原题", SortTitle: "A sort",
		Plot: "Line1\nLine2 & <b>bold</b>", Outline: "outline", Tagline: "tag line",
		Premiered: "2021-03-04", ReleaseDate: "2021-03-05", Year: "2021",
		Runtime: 123, Rating: 7.5,
		Ratings: []Rating{{Name: "imdb", Value: 8.1, Votes: 1000, Max: 10, Default: true}, {Name: "tmdb", Value: 7}},
		Num:     "ABC-123", ID: "ABC-123",
		UniqueIDs: []UniqueID{{Type: "imdb", Value: "tt1", Default: true}, {Type: "tmdb", Value: "42"}},
		Studio:    "S", Maker: "M", Label: "L", Set: "My Collection", Director: "Dir",
		Actors: []Actor{{Name: "A1", Role: "R1", Thumb: "http://x/a1.jpg", Order: 1}, {Name: "A2"}},
		Genres: []string{"g1", "g2"}, Tags: []string{"t1", "t2"},
		Thumb: "http://x/thumb.jpg", Poster: "http://x/poster.jpg",
		Fanart: []string{"http://x/f1.jpg", "http://x/f2.jpg"}, ExtraFanart: []string{"http://x/e1.jpg"},
		Trailer: "http://x/t.mp4", DateAdded: "2024-01-02 03:04:05", LockData: true,
		ExtraNodes: []ExtraNode{
			{Name: "customtag", Attrs: []Attr{{"attr", "1"}}, Children: []ExtraNode{{Name: "child", Text: "x"}}},
			{Name: "epbookmark", Text: "12.5"},
			{Name: "empty"},
		},
	}
}

func TestRoundTrip(t *testing.T) {
	doc := fullDoc()
	out, err := Render(doc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+"\n<movie>") {
		t.Fatalf("bad header: %s", out)
	}
	got, err := Parse(out)
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, out)
	}
	if !reflect.DeepEqual(got, doc) {
		t.Fatalf("round trip mismatch\n got: %#v\nwant: %#v\nxml:\n%s", got, doc, out)
	}
	// 二次渲染稳定
	out2, _ := Render(got)
	if string(out) != string(out2) {
		t.Fatalf("render not stable:\n%s\n---\n%s", out, out2)
	}
}

func TestRenderOmitsEmptyAndDerivesYear(t *testing.T) {
	out, err := Render(&Document{OriginalTitle: "Only", Premiered: "1999-12-31"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{"<originaltitle>Only</originaltitle>", "<year>1999</year>"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in\n%s", want, s)
		}
	}
	for _, no := range []string{"<title>", "<plot>", "<runtime>", "<rating>", "<ratings>", "<set>", "<fanart>", "<lockdata>", "<thumb"} {
		if strings.Contains(s, no) {
			t.Errorf("unexpected %s in\n%s", no, s)
		}
	}
	// 显式 Year 优先
	out, _ = Render(&Document{Title: "T", Year: "2000", Premiered: "1999-01-01"})
	if !strings.Contains(string(out), "<year>2000</year>") {
		t.Errorf("explicit year lost: %s", out)
	}
	// ReleaseDate 兜底
	out, _ = Render(&Document{Title: "T", ReleaseDate: "2010-05-06"})
	if !strings.Contains(string(out), "<year>2010</year>") {
		t.Errorf("year from releasedate missing: %s", out)
	}
}

func TestRenderShapes(t *testing.T) {
	out, err := Render(&Document{Title: "T", Poster: "p.jpg", Thumb: "t.jpg", Fanart: []string{"f.jpg"}, ExtraFanart: []string{"e.jpg"}, Set: "S"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{
		`<thumb aspect="poster">p.jpg</thumb>`,
		"<thumb>t.jpg</thumb>",
		"<fanart>\n    <thumb>f.jpg</thumb>\n  </fanart>",
		"<extrafanart>\n    <thumb>e.jpg</thumb>\n  </extrafanart>",
		"<set>\n    <name>S</name>\n  </set>",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
}

func TestRenderErrors(t *testing.T) {
	for name, d := range map[string]*Document{
		"nil":        nil,
		"empty":      {},
		"whitespace": {Title: "  ", OriginalTitle: "\x01"},
	} {
		if _, err := Render(d); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestXMLEscaping(t *testing.T) {
	d := &Document{Title: "A & B <C>", Plot: "x & y < z > w", ExtraNodes: []ExtraNode{
		{Name: "n", Attrs: []Attr{{"a", `q"<&>` + "\n"}}, Text: "1 < 2 & 3"},
	}}
	out, err := Render(d)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, "<plot>x &amp; y &lt; z &gt; w</plot>") {
		t.Errorf("plot not escaped:\n%s", s)
	}
	got, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.ExtraNodes, d.ExtraNodes) || got.Plot != d.Plot || got.Title != d.Title {
		t.Fatalf("escape round trip failed: %#v", got)
	}
}

func TestIllegalCharsRemoved(t *testing.T) {
	d := &Document{Title: "a\x00b\x08c\x0bd\x1fe\ufffe\uffff", Plot: "p\x01q\tr", Genres: []string{"g\x02"},
		ExtraNodes: []ExtraNode{{Name: "n", Text: "x\x03y"}}}
	out, err := Render(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range string(out) {
		if !isXMLChar(r) {
			t.Fatalf("illegal char %U in output", r)
		}
	}
	got, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "abcde" || got.Plot != "pq\tr" || got.Genres[0] != "g" || got.ExtraNodes[0].Text != "xy" {
		t.Fatalf("unexpected: %#v", got)
	}
	// 解析侧也剔除
	got, err = Parse([]byte("<movie><title>a\x00b\x01</title></movie>"))
	if err != nil || got.Title != "ab" {
		t.Fatalf("parse sanitize: %v %#v", err, got)
	}
}

func TestParseTolerant(t *testing.T) {
	tests := []struct {
		name  string
		input string
		check func(t *testing.T, d *Document)
	}{
		{"bom", "\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<movie><title>BOM</title></movie>",
			func(t *testing.T, d *Document) { eq(t, d.Title, "BOM") }},
		{"foreign encoding declared", "<?xml version=\"1.0\" encoding=\"GBK\"?><movie><title>中文</title></movie>",
			func(t *testing.T, d *Document) { eq(t, d.Title, "中文") }},
		{"utf-16 declared but utf8", "<?xml version=\"1.0\" encoding=\"utf-16\"?><movie><title>x</title></movie>",
			func(t *testing.T, d *Document) { eq(t, d.Title, "x") }},
		{"leading whitespace and case", "\n  <?xml version='1.0'?>\n<Movie><TITLE> T </TITLE></Movie>",
			func(t *testing.T, d *Document) { eq(t, d.Title, "T") }},
		{"fanart", "<movie><title>t</title><fanart><thumb>a</thumb><thumb preview=\"p\">b</thumb></fanart></movie>",
			func(t *testing.T, d *Document) { eq(t, d.Fanart, []string{"a", "b"}) }},
		{"fanart plain text", "<movie><title>t</title><fanart>a</fanart></movie>",
			func(t *testing.T, d *Document) { eq(t, d.Fanart, []string{"a"}) }},
		{"extrafanart", "<movie><title>t</title><extrafanart><thumb>e1</thumb><thumb>e2</thumb></extrafanart></movie>",
			func(t *testing.T, d *Document) { eq(t, d.ExtraFanart, []string{"e1", "e2"}) }},
		{"thumb aspects", `<movie><title>t</title><thumb>plain</thumb><thumb aspect="poster">pp</thumb><thumb aspect="banner">bb</thumb></movie>`,
			func(t *testing.T, d *Document) {
				eq(t, d.Thumb, "plain")
				eq(t, d.Poster, "pp")
				eq(t, len(d.ExtraNodes), 1)
				eq(t, d.ExtraNodes[0].Text, "bb")
				eq(t, d.ExtraNodes[0].Attrs, []Attr{{"aspect", "banner"}})
			}},
		{"kodi set name", "<movie><title>t</title><set><name>Coll</name><overview>o</overview></set></movie>",
			func(t *testing.T, d *Document) { eq(t, d.Set, "Coll") }},
		{"plain set", "<movie><title>t</title><set>Coll2</set></movie>",
			func(t *testing.T, d *Document) { eq(t, d.Set, "Coll2") }},
		{"lockdata", "<movie><title>t</title><lockdata>true</lockdata></movie>",
			func(t *testing.T, d *Document) { eq(t, d.LockData, true) }},
		{"lockdata false", "<movie><title>t</title><lockdata>false</lockdata></movie>",
			func(t *testing.T, d *Document) { eq(t, d.LockData, false) }},
		{"ratings", `<movie><title>t</title><rating>6.5</rating><ratings><rating name="imdb" max="10" default="true"><value>8.2</value><votes>123</votes></rating><rating name="x"><value>1</value></rating></ratings></movie>`,
			func(t *testing.T, d *Document) {
				eq(t, d.Rating, 6.5)
				eq(t, d.Ratings, []Rating{{Name: "imdb", Value: 8.2, Votes: 123, Max: 10, Default: true}, {Name: "x", Value: 1}})
			}},
		{"uniqueid", `<movie><title>t</title><uniqueid type="imdb" default="true">tt1</uniqueid><uniqueid type="tmdb">2</uniqueid></movie>`,
			func(t *testing.T, d *Document) {
				eq(t, d.UniqueIDs, []UniqueID{{"imdb", "tt1", true}, {"tmdb", "2", false}})
			}},
		{"actors", `<movie><title>t</title><actor><name>A</name><role>R</role><thumb>u</thumb><order>3</order></actor><actor><role>noname</role></actor></movie>`,
			func(t *testing.T, d *Document) { eq(t, d.Actors, []Actor{{"A", "R", "u", 3}}) }},
		{"genres tags runtime year", `<movie><title>t</title><genre>a</genre><genre>b</genre><genre> </genre><tag>x</tag><runtime>95 min</runtime><year>2020</year></movie>`,
			func(t *testing.T, d *Document) {
				eq(t, d.Genres, []string{"a", "b"})
				eq(t, d.Tags, []string{"x"})
				eq(t, d.Runtime, 95)
				eq(t, d.Year, "2020")
			}},
		{"cdata and entities", `<movie><title><![CDATA[A & <B>]]></title><plot>x &amp; y &nbsp; z</plot></movie>`,
			func(t *testing.T, d *Document) {
				eq(t, d.Title, "A & <B>")
				if !strings.HasPrefix(d.Plot, "x & y") {
					t.Errorf("plot=%q", d.Plot)
				}
			}},
		{"comment ignored", `<movie><!-- hi --><title>t</title></movie>`,
			func(t *testing.T, d *Document) { eq(t, d.Title, "t"); eq(t, len(d.ExtraNodes), 0) }},
		{"unknown tags preserved", `<movie><title>t</title><customtag attr="1"><child>x</child><child>y</child></customtag><epbookmark>12.5</epbookmark><empty/><after>z</after></movie>`,
			func(t *testing.T, d *Document) {
				eq(t, d.ExtraNodes, []ExtraNode{
					{Name: "customtag", Attrs: []Attr{{"attr", "1"}}, Children: []ExtraNode{{Name: "child", Text: "x"}, {Name: "child", Text: "y"}}},
					{Name: "epbookmark", Text: "12.5"},
					{Name: "empty"},
					{Name: "after", Text: "z"},
				})
			}},
		{"trailing content ignored", `<movie><title>t</title></movie><junk>`,
			func(t *testing.T, d *Document) { eq(t, d.Title, "t") }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, err := Parse([]byte(tc.input))
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, d)
		})
	}
}

func TestUnknownNodesSurviveRerender(t *testing.T) {
	in := `<?xml version="1.0" encoding="utf-8"?>
<movie>
  <title>t</title>
  <customtag attr="1"><child>x</child></customtag>
  <epbookmark>99</epbookmark>
  <x:ns xmlns:x="urn:x" x:a="b"><x:c>1</x:c></x:ns>
</movie>`
	d, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Render(d)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{`<customtag attr="1">`, "<child>x</child>", "<epbookmark>99</epbookmark>", `<x:ns xmlns:x="urn:x" x:a="b">`, "<x:c>1</x:c>"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	d2, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(d.ExtraNodes, d2.ExtraNodes) {
		t.Fatalf("extra nodes differ: %#v vs %#v", d.ExtraNodes, d2.ExtraNodes)
	}
}

func TestParseErrors(t *testing.T) {
	for name, in := range map[string]string{
		"empty":         "",
		"whitespace":    "  \n\t ",
		"bom only":      "\xef\xbb\xbf",
		"not movie":     "<tvshow><title>x</title></tvshow>",
		"not xml":       "hello world",
		"unclosed root": "<movie><title>x</title>",
		"mismatch":      "<movie><title>x</movie>",
		"truncated tag": "<movie><title",
		"stray end":     "</movie>",
	} {
		t.Run(name, func(t *testing.T) {
			if d, err := Parse([]byte(in)); err == nil {
				t.Fatalf("expected error, got %#v", d)
			}
		})
	}
}

func TestIsLockedAndFieldNames(t *testing.T) {
	if !IsLocked([]string{"Title", " PLOT "}, "title") || !IsLocked([]string{"Title", " PLOT "}, "plot") {
		t.Error("case-insensitive lock failed")
	}
	if IsLocked([]string{"title"}, "plot") || IsLocked(nil, "title") || IsLocked([]string{"title"}, "") {
		t.Error("unexpected lock")
	}
	// 词表与合并实现一致
	if len(FieldNames) != len(fieldCopiers) {
		t.Errorf("FieldNames=%d copiers=%d", len(FieldNames), len(fieldCopiers))
	}
	for _, n := range FieldNames {
		if _, ok := fieldCopiers[n]; !ok {
			t.Errorf("no copier for %s", n)
		}
	}
}

func TestMergeLocked(t *testing.T) {
	existing := func() *Document {
		d := fullDoc()
		d.LockData = false
		return d
	}
	incoming := func() *Document {
		return &Document{
			Title: "New Title", OriginalTitle: "New Orig", Plot: "new plot", Runtime: 90, Rating: 5,
			Genres: []string{"new"}, Actors: []Actor{{Name: "N"}}, Poster: "new.jpg", Fanart: []string{"nf"},
			DateAdded: "2030-01-01",
			ExtraNodes: []ExtraNode{
				{Name: "customtag", Attrs: []Attr{{"attr", "1"}}, Children: []ExtraNode{{Name: "child", Text: "INCOMING"}}},
				{Name: "newnode", Text: "n"},
			},
		}
	}
	tests := []struct {
		name   string
		locked []string
		check  func(t *testing.T, r *Document)
	}{
		{"none locked", nil, func(t *testing.T, r *Document) {
			eq(t, r.Title, "New Title")
			eq(t, r.Plot, "new plot")
			eq(t, r.Genres, []string{"new"})
			eq(t, r.Studio, "")
			eq(t, r.DateAdded, "2024-01-02 03:04:05") // 始终保留
		}},
		{"title+plot", []string{"TITLE", "plot"}, func(t *testing.T, r *Document) {
			eq(t, r.Title, "Title A")
			eq(t, r.Plot, "Line1\nLine2 & <b>bold</b>")
			eq(t, r.OriginalTitle, "New Orig")
			eq(t, r.Runtime, 90)
		}},
		{"slices", []string{"actors", "genres", "fanart", "poster"}, func(t *testing.T, r *Document) {
			eq(t, r.Actors, fullDoc().Actors)
			eq(t, r.Genres, []string{"g1", "g2"})
			eq(t, r.Fanart, []string{"http://x/f1.jpg", "http://x/f2.jpg"})
			eq(t, r.Poster, "http://x/poster.jpg")
			eq(t, r.Runtime, 90)
		}},
		{"all names", FieldNames, func(t *testing.T, r *Document) {
			want := existing()
			want.ExtraNodes = r.ExtraNodes // 单独验证
			eq(t, r, want)
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ex, in := existing(), incoming()
			r := MergeLocked(ex, in, tc.locked)
			tc.check(t, r)
			// 入参未被修改
			eq(t, ex, existing())
			eq(t, in, incoming())
		})
	}

	t.Run("extra nodes existing wins and union", func(t *testing.T) {
		r := MergeLocked(existing(), incoming(), nil)
		eq(t, len(r.ExtraNodes), 4) // customtag(existing), epbookmark, empty, newnode
		eq(t, r.ExtraNodes[0].Children[0].Text, "x")
		eq(t, r.ExtraNodes[3].Name, "newnode")
	})

	t.Run("LockData keeps all known fields", func(t *testing.T) {
		ex := existing()
		ex.LockData = true
		r := MergeLocked(ex, incoming(), nil)
		want := existing()
		want.LockData = true
		want.ExtraNodes = r.ExtraNodes
		eq(t, r, want)
	})

	t.Run("LockData OR-ed", func(t *testing.T) {
		in := incoming()
		in.LockData = true
		r := MergeLocked(existing(), in, nil)
		eq(t, r.LockData, true)
		eq(t, r.Title, "New Title")
	})

	t.Run("dateadded only from existing when non-empty", func(t *testing.T) {
		ex := existing()
		ex.DateAdded = ""
		r := MergeLocked(ex, incoming(), nil)
		eq(t, r.DateAdded, "2030-01-01")
	})

	t.Run("nil existing", func(t *testing.T) {
		in := incoming()
		r := MergeLocked(nil, in, []string{"title"})
		eq(t, r, incoming())
		r.Genres[0] = "mut"
		r.ExtraNodes[0].Children[0].Text = "mut"
		eq(t, in, incoming())
	})

	t.Run("nil incoming", func(t *testing.T) {
		ex := existing()
		r := MergeLocked(ex, nil, nil)
		eq(t, r, existing())
		r.Actors[0].Name = "mut"
		r.ExtraNodes[0].Attrs[0].Value = "mut"
		eq(t, ex, existing())
	})

	t.Run("both nil", func(t *testing.T) {
		if r := MergeLocked(nil, nil, nil); r == nil {
			t.Fatal("nil result")
		}
	})

	t.Run("result does not alias inputs", func(t *testing.T) {
		ex, in := existing(), incoming()
		r := MergeLocked(ex, in, []string{"actors", "genres"})
		r.Actors[0].Name = "mut"
		r.Genres[0] = "mut"
		r.Fanart[0] = "mut"
		eq(t, ex, existing())
		eq(t, in, incoming())
	})
}

func TestMergeThenRender(t *testing.T) {
	old := "<movie><title>Mine</title><plot>my plot</plot><epbookmark>5</epbookmark><lockdata>false</lockdata><dateadded>2020-01-01</dateadded></movie>"
	ex, err := Parse([]byte(old))
	if err != nil {
		t.Fatal(err)
	}
	merged := MergeLocked(ex, &Document{Title: "Scraped", Plot: "scraped plot"}, []string{"title"})
	out, err := Render(merged)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{"<title>Mine</title>", "<plot>scraped plot</plot>", "<epbookmark>5</epbookmark>", "<dateadded>2020-01-01</dateadded>"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
}

func TestIsLockedAndMergeLockedAliases(t *testing.T) {
	cases := []struct {
		locked []string
		query  string
		want   bool
	}{
		{[]string{"summary"}, "plot", true},
		{[]string{"plot"}, "summary", true},
		{[]string{"original_title"}, "originaltitle", true},
		{[]string{"release_date"}, "premiered", true},
		{[]string{"release_date"}, "releasedate", true},
		{[]string{"series"}, "set", true},
		{[]string{"number"}, "num", true},
		{[]string{"studio"}, "maker", true},
		{[]string{"score"}, "rating", true},
		{[]string{"year"}, "year", true},
		{[]string{"runtime"}, "runtime", true},
	}
	for _, tc := range cases {
		if got := IsLocked(tc.locked, tc.query); got != tc.want {
			t.Errorf("IsLocked(%v, %q) = %v, want %v", tc.locked, tc.query, got, tc.want)
		}
	}

	ex := fullDoc()
	ex.LockData = false
	in := &Document{
		Title:         "Incoming Title",
		OriginalTitle: "Incoming Orig",
		Plot:          "Incoming Plot",
		Premiered:     "2026-01-01",
		ReleaseDate:   "2026-01-01",
		Year:          "2026",
		Runtime:       999,
		Num:           "NEW-999",
		Set:           "Incoming Set",
		Studio:        "Incoming Studio",
		Maker:         "Incoming Maker",
	}
	merged := MergeLocked(ex, in, []string{"summary", "original_title", "release_date", "series", "number", "year", "runtime"})
	eq(t, merged.Plot, ex.Plot)
	eq(t, merged.OriginalTitle, ex.OriginalTitle)
	eq(t, merged.Premiered, ex.Premiered)
	eq(t, merged.ReleaseDate, ex.ReleaseDate)
	eq(t, merged.Set, ex.Set)
	eq(t, merged.Num, ex.Num)
	eq(t, merged.Year, ex.Year)
	eq(t, merged.Runtime, ex.Runtime)
	eq(t, merged.Title, "Incoming Title")
}

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}
