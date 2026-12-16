package providers

import (
	"bytes"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// ---- HTML query helpers (thin layer over golang.org/x/net/html) --------------------

// ParseHTML parses an HTML document.
func ParseHTML(b []byte) (*html.Node, error) { return html.Parse(bytes.NewReader(b)) }

// Pred is a node predicate.
type Pred func(*html.Node) bool

// Find returns the first element (depth-first) under n matching all preds.
func Find(n *html.Node, preds ...Pred) *html.Node {
	var res *html.Node
	var walk func(*html.Node) bool
	walk = func(c *html.Node) bool {
		if c.Type == html.ElementNode && matchAll(c, preds) {
			res = c
			return true
		}
		for ch := c.FirstChild; ch != nil; ch = ch.NextSibling {
			if walk(ch) {
				return true
			}
		}
		return false
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if walk(ch) {
			break
		}
	}
	return res
}

// FindAll returns every element under n matching all preds in document order.
func FindAll(n *html.Node, preds ...Pred) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(c *html.Node) {
		if c.Type == html.ElementNode && matchAll(c, preds) {
			out = append(out, c)
		}
		for ch := c.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		walk(ch)
	}
	return out
}

func matchAll(n *html.Node, preds []Pred) bool {
	for _, p := range preds {
		if !p(n) {
			return false
		}
	}
	return true
}

// Tag matches an element tag name.
func Tag(name string) Pred {
	return func(n *html.Node) bool { return n.Data == name }
}

// ID matches id="...".
func ID(id string) Pred {
	return func(n *html.Node) bool { return Attr(n, "id") == id }
}

// Class matches elements having the whole class token.
func Class(class string) Pred {
	return func(n *html.Node) bool { return HasClass(n, class) }
}

// AttrEq matches attribute equality.
func AttrEq(key, val string) Pred {
	return func(n *html.Node) bool { return Attr(n, key) == val }
}

// AttrContains matches attribute substring.
func AttrContains(key, sub string) Pred {
	return func(n *html.Node) bool { return strings.Contains(Attr(n, key), sub) }
}

// HasAttr matches elements that carry the attribute.
func HasAttr(key string) Pred {
	return func(n *html.Node) bool {
		for _, a := range n.Attr {
			if a.Key == key {
				return true
			}
		}
		return false
	}
}

// Attr returns the attribute value ("" if absent).
func Attr(n *html.Node, key string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// HasClass reports whether n has the class token.
func HasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(Attr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

var wsRe = regexp.MustCompile(`\s+`)

// Text returns the whitespace-collapsed text content of n.
func Text(n *html.Node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(c *html.Node) {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
			b.WriteByte(' ')
		}
		if c.Type == html.ElementNode && (c.Data == "script" || c.Data == "style") {
			return
		}
		for ch := c.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return strings.TrimSpace(wsRe.ReplaceAllString(b.String(), " "))
}

// Meta returns <meta property|name="key" content="..."> content.
func Meta(doc *html.Node, key string) string {
	for _, n := range FindAll(doc, Tag("meta")) {
		if Attr(n, "property") == key || Attr(n, "name") == key {
			if c := strings.TrimSpace(Attr(n, "content")); c != "" {
				return c
			}
		}
	}
	return ""
}

// ScriptByID returns the raw text of <script id="id">.
func ScriptByID(doc *html.Node, id string) string {
	n := Find(doc, Tag("script"), ID(id))
	if n == nil || n.FirstChild == nil {
		return ""
	}
	return n.FirstChild.Data
}

// ---- value helpers ------------------------------------------------------------

// AbsURL resolves ref against base ("//cdn/x" and "/x" supported).
func AbsURL(base, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if strings.HasPrefix(ref, "//") {
		scheme := "https:"
		if strings.HasPrefix(base, "http://") {
			scheme = "http:"
		}
		return scheme + ref
	}
	b, err := url.Parse(base)
	if err != nil {
		return ref
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

// FirstNonEmpty returns the first non-blank value.
func FirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

var dateRe = regexp.MustCompile(`((?:19|20)\d{2})\s*[-/.年]\s*(\d{1,2})\s*[-/.月]\s*(\d{1,2})`)

// NormDate converts "2023/5/1", "2023年05月01日", "2023-05-01T00:00:00Z" to "2023-05-01" ("" if none).
func NormDate(s string) string {
	m := dateRe.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	mo, _ := strconv.Atoi(m[2])
	d, _ := strconv.Atoi(m[3])
	if mo < 1 || mo > 12 || d < 1 || d > 31 {
		return ""
	}
	return m[1] + "-" + pad2(mo) + "-" + pad2(d)
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

var minutesRe = regexp.MustCompile(`(\d{1,4})\s*(?:分|min|minutes|分鐘|分钟)?`)

// ParseMinutes extracts the first integer minutes value ("120分", "120 min", "120").
func ParseMinutes(s string) int {
	m := minutesRe.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// ParseScore extracts a float score ("4.5", "4.5分, by 120 users").
func ParseScore(s string) float64 {
	m := regexp.MustCompile(`\d+(?:\.\d+)?`).FindString(s)
	if m == "" {
		return 0
	}
	f, _ := strconv.ParseFloat(m, 64)
	return f
}

// SplitNames splits actor/genre lists on common delimiters and de-duplicates.
func SplitNames(s string) []string {
	f := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '、' || r == '/' || r == '，' || r == '|' || r == ';' || r == '\n'
	})
	out := make([]string, 0, len(f))
	seen := map[string]struct{}{}
	for _, v := range f {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[strings.ToLower(v)]; ok {
			continue
		}
		seen[strings.ToLower(v)] = struct{}{}
		out = append(out, v)
	}
	return out
}

// CleanText trims and collapses whitespace.
func CleanText(s string) string { return strings.TrimSpace(wsRe.ReplaceAllString(s, " ")) }

// StripTitleNumber removes a leading "NUMBER " from a title ("SSIS-001 Title" -> "Title").
func StripTitleNumber(title, number string) string {
	t := strings.TrimSpace(title)
	n := strings.TrimSpace(number)
	if n == "" || len(t) < len(n) {
		return t
	}
	if strings.EqualFold(t[:len(n)], n) {
		return strings.TrimSpace(strings.TrimLeft(t[len(n):], " -:：　"))
	}
	return t
}

func checkHTMLDocError(doc *html.Node, pageURL string, extraTitles ...string) error {
	if doc == nil {
		return nil
	}
	bodyText := Text(Find(doc, Tag("body")))
	if bodyText == "" {
		bodyText = Text(doc)
	}
	titles := make([]string, 0, len(extraTitles)+3)
	titles = append(titles, extraTitles...)
	titles = append(titles, Text(Find(doc, Tag("title"))), Text(Find(doc, Tag("h1"))), Meta(doc, "og:title"))
	checked := false
	for _, t := range titles {
		t = CleanText(t)
		if t == "" {
			continue
		}
		checked = true
		if err := LooksLikeErrorPage(t, bodyText); err != nil {
			var he *HTTPError
			if errors.As(err, &he) && he.URL == "" {
				he.URL = pageURL
			}
			return err
		}
	}
	if !checked {
		if err := LooksLikeErrorPage("", bodyText); err != nil {
			var he *HTTPError
			if errors.As(err, &he) && he.URL == "" {
				he.URL = pageURL
			}
			return err
		}
	}
	return nil
}

func checkHTMLBodyError(body []byte, pageURL string, extraTitles ...string) error {
	doc, err := ParseHTML(body)
	if err != nil {
		return nil
	}
	return checkHTMLDocError(doc, pageURL, extraTitles...)
}
