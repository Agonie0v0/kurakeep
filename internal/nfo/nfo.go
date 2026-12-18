// Package nfo 实现 Emby/Jellyfin/Kodi movie.nfo 的解析、渲染与合并。
package nfo

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

// Rating 对应 <ratings><rating name= max= default=><value/><votes/></rating></ratings>。
type Rating struct {
	Name    string
	Value   float64
	Votes   int
	Max     int
	Default bool
}

// UniqueID 对应 <uniqueid type= default=>value</uniqueid>。
type UniqueID struct {
	Type    string
	Value   string
	Default bool
}

// Actor 对应 <actor>。
type Actor struct {
	Name  string
	Role  string
	Thumb string
	Order int
}

// Attr 是 XML 属性（保留原始限定名，如 xmlns:x）。
type Attr struct {
	Name  string
	Value string
}

// ExtraNode 保存未知的顶层元素，原样保留属性、子节点与文本。
type ExtraNode struct {
	Name     string
	Attrs    []Attr
	Text     string
	Children []ExtraNode
}

// Document 是 movie.nfo 的内存表示。
type Document struct {
	Title         string
	OriginalTitle string
	SortTitle     string
	Plot          string
	Outline       string
	Tagline       string
	Premiered     string
	ReleaseDate   string
	Year          string
	Runtime       int // 分钟
	Rating        float64
	Ratings       []Rating
	Num           string
	ID            string
	UniqueIDs     []UniqueID
	Studio        string
	Maker         string
	Label         string
	Set           string
	Director      string
	Actors        []Actor
	Genres        []string
	Tags          []string
	Thumb         string
	Poster        string
	Fanart        []string
	ExtraFanart   []string
	Trailer       string
	DateAdded     string
	LockData      bool
	ExtraNodes    []ExtraNode
}

// ---------- 清洗 ----------

func isXMLChar(r rune) bool {
	return r == 0x9 || r == 0xA || r == 0xD ||
		(r >= 0x20 && r <= 0xD7FF) ||
		(r >= 0xE000 && r <= 0xFFFD) ||
		(r >= 0x10000 && r <= 0x10FFFF)
}

// sanitize 移除 XML 1.0 非法字符与无效 UTF-8 字节。
func sanitize(s string) string {
	ok := true
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && w <= 1) || !isXMLChar(r) {
			ok = false
			break
		}
		i += w
	}
	if ok {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		i += w
		if (r == utf8.RuneError && w <= 1) || !isXMLChar(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ---------- 解析 ----------

var (
	errEmpty   = errors.New("nfo: empty input")
	errNotNFO  = errors.New("nfo: root element is not <movie>")
	errPartial = errors.New("nfo: unexpected end of XML")
)

func qname(n xml.Name) string {
	if n.Space != "" {
		return n.Space + ":" + n.Local
	}
	return n.Local
}

type frame struct {
	node ExtraNode
	text strings.Builder
}

// parseTree 把根元素解析为通用节点树。
func parseTree(data []byte) (*ExtraNode, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	dec.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }

	var stack []*frame
	for {
		tok, err := dec.RawToken()
		if err == io.EOF {
			return nil, errPartial
		}
		if err != nil {
			return nil, fmt.Errorf("nfo: malformed XML: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			f := &frame{node: ExtraNode{Name: qname(t.Name)}}
			for _, a := range t.Attr {
				f.node.Attrs = append(f.node.Attrs, Attr{Name: qname(a.Name), Value: a.Value})
			}
			stack = append(stack, f)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, errors.New("nfo: malformed XML: unexpected end element")
			}
			f := stack[len(stack)-1]
			if f.node.Name != qname(t.Name) {
				return nil, fmt.Errorf("nfo: malformed XML: element <%s> closed by </%s>", f.node.Name, qname(t.Name))
			}
			stack = stack[:len(stack)-1]
			if len(f.node.Children) == 0 {
				f.node.Text = f.text.String()
			} else {
				f.node.Text = strings.TrimSpace(f.text.String())
			}
			if len(stack) == 0 {
				return &f.node, nil
			}
			p := stack[len(stack)-1]
			p.node.Children = append(p.node.Children, f.node)
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text.Write(t)
			}
		}
	}
}

// Parse 容错解析 movie.nfo。
func Parse(data []byte) (*Document, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	s := sanitize(string(data))
	s = strings.TrimPrefix(s, "\ufeff")
	if strings.TrimSpace(s) == "" {
		return nil, errEmpty
	}
	// 容忍 <?xml ?> 之前的空白
	s = strings.TrimLeft(s, " \t\r\n")
	root, err := parseTree([]byte(s))
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(root.Name, "movie") {
		return nil, errNotNFO
	}
	return fromTree(root), nil
}

func (n *ExtraNode) text() string { return strings.TrimSpace(n.Text) }

func (n *ExtraNode) attr(name string) string {
	for _, a := range n.Attrs {
		if strings.EqualFold(a.Name, name) {
			return a.Value
		}
	}
	return ""
}

func (n *ExtraNode) child(name string) *ExtraNode {
	for i := range n.Children {
		if strings.EqualFold(n.Children[i].Name, name) {
			return &n.Children[i]
		}
	}
	return nil
}

func parseBool(s string) bool {
	return strings.EqualFold(strings.TrimSpace(s), "true") || strings.TrimSpace(s) == "1"
}

func parseFloat(s string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return f
}

// parseLeadingInt 解析前导整数（"120 min" => 120）。
func parseLeadingInt(s string) int {
	s = strings.TrimSpace(s)
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	v, err := strconv.Atoi(s[:end])
	if err != nil {
		return 0
	}
	return v
}

// thumbs 收集节点内 <thumb> 子节点文本；无子节点时取自身文本。
func thumbs(n *ExtraNode) []string {
	var out []string
	if len(n.Children) == 0 {
		if t := n.text(); t != "" {
			out = append(out, t)
		}
		return out
	}
	for i := range n.Children {
		if strings.EqualFold(n.Children[i].Name, "thumb") {
			if t := n.Children[i].text(); t != "" {
				out = append(out, t)
			}
		}
	}
	return out
}

func setFirst(dst *string, v string) {
	if *dst == "" {
		*dst = v
	}
}

func fromTree(root *ExtraNode) *Document {
	d := &Document{}
	for i := range root.Children {
		n := &root.Children[i]
		switch strings.ToLower(n.Name) {
		case "title":
			setFirst(&d.Title, n.text())
		case "originaltitle":
			setFirst(&d.OriginalTitle, n.text())
		case "sorttitle":
			setFirst(&d.SortTitle, n.text())
		case "plot":
			setFirst(&d.Plot, n.text())
		case "outline":
			setFirst(&d.Outline, n.text())
		case "tagline":
			setFirst(&d.Tagline, n.text())
		case "premiered":
			setFirst(&d.Premiered, n.text())
		case "releasedate":
			setFirst(&d.ReleaseDate, n.text())
		case "year":
			setFirst(&d.Year, n.text())
		case "runtime":
			if d.Runtime == 0 {
				d.Runtime = parseLeadingInt(n.text())
			}
		case "rating":
			if d.Rating == 0 {
				d.Rating = parseFloat(n.text())
			}
		case "ratings":
			for j := range n.Children {
				c := &n.Children[j]
				if !strings.EqualFold(c.Name, "rating") {
					continue
				}
				r := Rating{
					Name:    c.attr("name"),
					Max:     parseLeadingInt(c.attr("max")),
					Default: parseBool(c.attr("default")),
				}
				if v := c.child("value"); v != nil {
					r.Value = parseFloat(v.text())
				}
				if v := c.child("votes"); v != nil {
					r.Votes = parseLeadingInt(v.text())
				}
				d.Ratings = append(d.Ratings, r)
			}
		case "num":
			setFirst(&d.Num, n.text())
		case "id":
			setFirst(&d.ID, n.text())
		case "uniqueid":
			if v := n.text(); v != "" {
				d.UniqueIDs = append(d.UniqueIDs, UniqueID{Type: n.attr("type"), Value: v, Default: parseBool(n.attr("default"))})
			}
		case "studio":
			setFirst(&d.Studio, n.text())
		case "maker":
			setFirst(&d.Maker, n.text())
		case "label":
			setFirst(&d.Label, n.text())
		case "set":
			if nm := n.child("name"); nm != nil {
				setFirst(&d.Set, nm.text())
			} else if len(n.Children) == 0 {
				setFirst(&d.Set, n.text())
			}
		case "director":
			setFirst(&d.Director, n.text())
		case "actor":
			a := Actor{}
			if c := n.child("name"); c != nil {
				a.Name = c.text()
			}
			if c := n.child("role"); c != nil {
				a.Role = c.text()
			}
			if c := n.child("thumb"); c != nil {
				a.Thumb = c.text()
			}
			if c := n.child("order"); c != nil {
				a.Order = parseLeadingInt(c.text())
			}
			if a.Name != "" {
				d.Actors = append(d.Actors, a)
			}
		case "genre":
			if v := n.text(); v != "" {
				d.Genres = append(d.Genres, v)
			}
		case "tag":
			if v := n.text(); v != "" {
				d.Tags = append(d.Tags, v)
			}
		case "thumb":
			switch strings.ToLower(strings.TrimSpace(n.attr("aspect"))) {
			case "":
				setFirst(&d.Thumb, n.text())
			case "poster":
				setFirst(&d.Poster, n.text())
			default:
				d.ExtraNodes = append(d.ExtraNodes, *n)
			}
		case "poster":
			setFirst(&d.Poster, n.text())
		case "fanart":
			d.Fanart = append(d.Fanart, thumbs(n)...)
		case "extrafanart":
			d.ExtraFanart = append(d.ExtraFanart, thumbs(n)...)
		case "trailer":
			setFirst(&d.Trailer, n.text())
		case "dateadded":
			setFirst(&d.DateAdded, n.text())
		case "lockdata":
			if parseBool(n.text()) {
				d.LockData = true
			}
		default:
			d.ExtraNodes = append(d.ExtraNodes, *n)
		}
	}
	return d
}

// ---------- 渲染 ----------

const header = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

func escText(s string) string {
	s = sanitize(s)
	if !strings.ContainsAny(s, "&<>") {
		return s
	}
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func escAttr(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;",
		"\n", "&#xA;", "\r", "&#xD;", "\t", "&#x9;").Replace(sanitize(s))
}

type writer struct{ b bytes.Buffer }

func (w *writer) indent(level int) {
	for i := 0; i < level; i++ {
		w.b.WriteString("  ")
	}
}

func attrString(kv ...string) string {
	var sb strings.Builder
	for i := 0; i+1 < len(kv); i += 2 {
		sb.WriteString(" " + kv[i] + `="` + escAttr(kv[i+1]) + `"`)
	}
	return sb.String()
}

// leaf 写 <name attrs>text</name>。
func (w *writer) leaf(level int, name, text string, kv ...string) {
	w.indent(level)
	w.b.WriteString("<" + name + attrString(kv...) + ">" + escText(text) + "</" + name + ">\n")
}

func (w *writer) optLeaf(level int, name, text string, kv ...string) {
	if strings.TrimSpace(sanitize(text)) == "" {
		return
	}
	w.leaf(level, name, text, kv...)
}

func (w *writer) open(level int, name string, kv ...string) {
	w.indent(level)
	w.b.WriteString("<" + name + attrString(kv...) + ">\n")
}

func (w *writer) close(level int, name string) {
	w.indent(level)
	w.b.WriteString("</" + name + ">\n")
}

func (w *writer) node(level int, n ExtraNode) {
	name := sanitize(n.Name)
	var sb strings.Builder
	for _, a := range n.Attrs {
		sb.WriteString(" " + sanitize(a.Name) + `="` + escAttr(a.Value) + `"`)
	}
	attrs := sb.String()
	w.indent(level)
	switch {
	case len(n.Children) == 0 && n.Text == "":
		w.b.WriteString("<" + name + attrs + "/>\n")
	case len(n.Children) == 0:
		w.b.WriteString("<" + name + attrs + ">" + escText(n.Text) + "</" + name + ">\n")
	default:
		w.b.WriteString("<" + name + attrs + ">")
		if n.Text != "" {
			w.b.WriteString(escText(n.Text))
		}
		w.b.WriteString("\n")
		for _, c := range n.Children {
			w.node(level+1, c)
		}
		w.indent(level)
		w.b.WriteString("</" + name + ">\n")
	}
}

func formatFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func deriveYear(d *Document) string {
	if y := strings.TrimSpace(d.Year); y != "" {
		return y
	}
	for _, s := range []string{d.Premiered, d.ReleaseDate} {
		s = strings.TrimSpace(s)
		if len(s) >= 4 && isDigits(s[:4]) {
			return s[:4]
		}
	}
	return ""
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// Render 生成 movie.nfo。Title 与 OriginalTitle 同时为空时报错。
func Render(d *Document) ([]byte, error) {
	if d == nil {
		return nil, errors.New("nfo: nil document")
	}
	if strings.TrimSpace(sanitize(d.Title)) == "" && strings.TrimSpace(sanitize(d.OriginalTitle)) == "" {
		return nil, errors.New("nfo: title and originaltitle are both empty")
	}
	w := &writer{}
	w.b.WriteString(header)
	w.b.WriteString("<movie>\n")
	const l = 1
	w.optLeaf(l, "title", d.Title)
	w.optLeaf(l, "originaltitle", d.OriginalTitle)
	w.optLeaf(l, "sorttitle", d.SortTitle)
	w.optLeaf(l, "plot", d.Plot)
	w.optLeaf(l, "outline", d.Outline)
	w.optLeaf(l, "tagline", d.Tagline)
	w.optLeaf(l, "premiered", d.Premiered)
	w.optLeaf(l, "releasedate", d.ReleaseDate)
	w.optLeaf(l, "year", deriveYear(d))
	if d.Runtime > 0 {
		w.leaf(l, "runtime", strconv.Itoa(d.Runtime))
	}
	if d.Rating != 0 {
		w.leaf(l, "rating", formatFloat(d.Rating))
	}
	if len(d.Ratings) > 0 {
		w.open(l, "ratings")
		for _, r := range d.Ratings {
			var kv []string
			if r.Name != "" {
				kv = append(kv, "name", r.Name)
			}
			if r.Max > 0 {
				kv = append(kv, "max", strconv.Itoa(r.Max))
			}
			if r.Default {
				kv = append(kv, "default", "true")
			}
			w.open(l+1, "rating", kv...)
			w.leaf(l+2, "value", formatFloat(r.Value))
			if r.Votes > 0 {
				w.leaf(l+2, "votes", strconv.Itoa(r.Votes))
			}
			w.close(l+1, "rating")
		}
		w.close(l, "ratings")
	}
	w.optLeaf(l, "num", d.Num)
	w.optLeaf(l, "id", d.ID)
	for _, u := range d.UniqueIDs {
		if strings.TrimSpace(sanitize(u.Value)) == "" {
			continue
		}
		var kv []string
		if u.Type != "" {
			kv = append(kv, "type", u.Type)
		}
		if u.Default {
			kv = append(kv, "default", "true")
		}
		w.leaf(l, "uniqueid", u.Value, kv...)
	}
	w.optLeaf(l, "studio", d.Studio)
	w.optLeaf(l, "maker", d.Maker)
	w.optLeaf(l, "label", d.Label)
	if strings.TrimSpace(sanitize(d.Set)) != "" {
		w.open(l, "set")
		w.leaf(l+1, "name", d.Set)
		w.close(l, "set")
	}
	w.optLeaf(l, "director", d.Director)
	for _, a := range d.Actors {
		if strings.TrimSpace(sanitize(a.Name)) == "" {
			continue
		}
		w.open(l, "actor")
		w.leaf(l+1, "name", a.Name)
		w.optLeaf(l+1, "role", a.Role)
		w.optLeaf(l+1, "thumb", a.Thumb)
		if a.Order > 0 {
			w.leaf(l+1, "order", strconv.Itoa(a.Order))
		}
		w.close(l, "actor")
	}
	for _, g := range d.Genres {
		w.optLeaf(l, "genre", g)
	}
	for _, t := range d.Tags {
		w.optLeaf(l, "tag", t)
	}
	w.optLeaf(l, "thumb", d.Thumb)
	w.optLeaf(l, "thumb", d.Poster, "aspect", "poster")
	writeThumbGroup(w, l, "fanart", d.Fanart)
	writeThumbGroup(w, l, "extrafanart", d.ExtraFanart)
	w.optLeaf(l, "trailer", d.Trailer)
	w.optLeaf(l, "dateadded", d.DateAdded)
	if d.LockData {
		w.leaf(l, "lockdata", "true")
	}
	for _, n := range d.ExtraNodes {
		if strings.TrimSpace(n.Name) == "" {
			continue
		}
		w.node(l, n)
	}
	w.b.WriteString("</movie>\n")
	return w.b.Bytes(), nil
}

func writeThumbGroup(w *writer, level int, name string, urls []string) {
	var keep []string
	for _, u := range urls {
		if strings.TrimSpace(sanitize(u)) != "" {
			keep = append(keep, u)
		}
	}
	if len(keep) == 0 {
		return
	}
	w.open(level, name)
	for _, u := range keep {
		w.leaf(level+1, "thumb", u)
	}
	w.close(level, name)
}

// ---------- 合并 ----------

// FieldNames 是可锁定字段词表（小写）。
var FieldNames = []string{
	"title", "originaltitle", "sorttitle", "plot", "outline", "tagline",
	"premiered", "releasedate", "year", "runtime", "rating", "ratings",
	"num", "id", "uniqueids", "studio", "maker", "label", "set", "director",
	"actors", "genres", "tags", "thumb", "poster", "fanart", "extrafanart",
	"trailer", "dateadded",
}

// IsLocked 判断 name 是否在 lockedFields 中（忽略大小写、首尾空白及字段别名）。
func IsLocked(lockedFields []string, name string) bool {
	canon := metadata.NormalizeLockedField(name)
	if canon == "" {
		return false
	}
	for _, f := range lockedFields {
		if metadata.NormalizeLockedField(f) == canon {
			return true
		}
	}
	return false
}

var fieldCopiers = map[string]func(dst, src *Document){
	"title":         func(d, s *Document) { d.Title = s.Title },
	"originaltitle": func(d, s *Document) { d.OriginalTitle = s.OriginalTitle },
	"sorttitle":     func(d, s *Document) { d.SortTitle = s.SortTitle },
	"plot":          func(d, s *Document) { d.Plot = s.Plot },
	"outline":       func(d, s *Document) { d.Outline = s.Outline },
	"tagline":       func(d, s *Document) { d.Tagline = s.Tagline },
	"premiered":     func(d, s *Document) { d.Premiered = s.Premiered },
	"releasedate":   func(d, s *Document) { d.ReleaseDate = s.ReleaseDate },
	"year":          func(d, s *Document) { d.Year = s.Year },
	"runtime":       func(d, s *Document) { d.Runtime = s.Runtime },
	"rating":        func(d, s *Document) { d.Rating = s.Rating },
	"ratings":       func(d, s *Document) { d.Ratings = s.Ratings },
	"num":           func(d, s *Document) { d.Num = s.Num },
	"id":            func(d, s *Document) { d.ID = s.ID },
	"uniqueids":     func(d, s *Document) { d.UniqueIDs = s.UniqueIDs },
	"studio":        func(d, s *Document) { d.Studio = s.Studio },
	"maker":         func(d, s *Document) { d.Maker = s.Maker },
	"label":         func(d, s *Document) { d.Label = s.Label },
	"set":           func(d, s *Document) { d.Set = s.Set },
	"director":      func(d, s *Document) { d.Director = s.Director },
	"actors":        func(d, s *Document) { d.Actors = s.Actors },
	"genres":        func(d, s *Document) { d.Genres = s.Genres },
	"tags":          func(d, s *Document) { d.Tags = s.Tags },
	"thumb":         func(d, s *Document) { d.Thumb = s.Thumb },
	"poster":        func(d, s *Document) { d.Poster = s.Poster },
	"fanart":        func(d, s *Document) { d.Fanart = s.Fanart },
	"extrafanart":   func(d, s *Document) { d.ExtraFanart = s.ExtraFanart },
	"trailer":       func(d, s *Document) { d.Trailer = s.Trailer },
	"dateadded":     func(d, s *Document) { d.DateAdded = s.DateAdded },
}

func (n ExtraNode) clone() ExtraNode {
	c := ExtraNode{Name: n.Name, Text: n.Text}
	if n.Attrs != nil {
		c.Attrs = append([]Attr(nil), n.Attrs...)
	}
	if n.Children != nil {
		c.Children = make([]ExtraNode, len(n.Children))
		for i, ch := range n.Children {
			c.Children[i] = ch.clone()
		}
	}
	return c
}

func (n ExtraNode) key() string {
	attrs := make([]string, len(n.Attrs))
	for i, a := range n.Attrs {
		attrs[i] = a.Name + "=" + a.Value
	}
	sort.Strings(attrs)
	return n.Name + "\x00" + strings.Join(attrs, "\x00")
}

// Clone 返回深拷贝。
func (d *Document) Clone() *Document {
	if d == nil {
		return nil
	}
	c := *d
	if d.Ratings != nil {
		c.Ratings = append([]Rating(nil), d.Ratings...)
	}
	if d.UniqueIDs != nil {
		c.UniqueIDs = append([]UniqueID(nil), d.UniqueIDs...)
	}
	if d.Actors != nil {
		c.Actors = append([]Actor(nil), d.Actors...)
	}
	if d.Genres != nil {
		c.Genres = append([]string(nil), d.Genres...)
	}
	if d.Tags != nil {
		c.Tags = append([]string(nil), d.Tags...)
	}
	if d.Fanart != nil {
		c.Fanart = append([]string(nil), d.Fanart...)
	}
	if d.ExtraFanart != nil {
		c.ExtraFanart = append([]string(nil), d.ExtraFanart...)
	}
	if d.ExtraNodes != nil {
		c.ExtraNodes = make([]ExtraNode, len(d.ExtraNodes))
		for i, n := range d.ExtraNodes {
			c.ExtraNodes[i] = n.clone()
		}
	}
	return &c
}

// MergeLocked 以 incoming 为基础，锁定字段（或 existing.LockData 时全部已知字段）保留 existing 的值。
// 未知节点：existing 优先，再追加 incoming 中 key 不冲突的节点。DateAdded 以 existing 非空值为准，LockData 取 OR。
// 不修改入参。
func MergeLocked(existing, incoming *Document, lockedFields []string) *Document {
	if existing == nil && incoming == nil {
		return &Document{}
	}
	if existing == nil {
		return incoming.Clone()
	}
	if incoming == nil {
		return existing.Clone()
	}
	ex := existing.Clone()
	res := incoming.Clone()

	for name, cp := range fieldCopiers {
		if ex.LockData || IsLocked(lockedFields, name) {
			cp(res, ex)
		}
	}
	if strings.TrimSpace(ex.DateAdded) != "" {
		res.DateAdded = ex.DateAdded
	}
	res.LockData = ex.LockData || incoming.LockData

	seen := make(map[string]struct{}, len(ex.ExtraNodes))
	nodes := make([]ExtraNode, 0, len(ex.ExtraNodes)+len(res.ExtraNodes))
	for _, n := range ex.ExtraNodes {
		seen[n.key()] = struct{}{}
		nodes = append(nodes, n)
	}
	for _, n := range res.ExtraNodes {
		if _, ok := seen[n.key()]; ok {
			continue
		}
		nodes = append(nodes, n)
	}
	if len(nodes) == 0 {
		nodes = nil
	}
	res.ExtraNodes = nodes
	return res
}
