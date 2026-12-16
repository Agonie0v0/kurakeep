package plugins

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---- JSON path --------------------------------------------------------------

type pathTok struct {
	kind int // 0 key, 1 index, 2 wildcard
	key  string
	idx  int
}

// parsePath parses `a.b[0].c`, `a[*].b`, `a.*.b`, `$.a['x y']`. Empty path = root.
func parsePath(p string) ([]pathTok, error) {
	p = strings.TrimSpace(p)
	p = strings.TrimPrefix(p, "$")
	p = strings.TrimPrefix(p, ".")
	var toks []pathTok
	i := 0
	for i < len(p) {
		switch p[i] {
		case '.':
			i++
		case '[':
			j := strings.IndexByte(p[i:], ']')
			if j < 0 {
				return nil, fmt.Errorf("json path %q: missing ]", p)
			}
			inner := strings.TrimSpace(p[i+1 : i+j])
			i += j + 1
			switch {
			case inner == "*":
				toks = append(toks, pathTok{kind: 2})
			case len(inner) >= 2 && (inner[0] == '\'' || inner[0] == '"') && inner[len(inner)-1] == inner[0]:
				toks = append(toks, pathTok{kind: 0, key: inner[1 : len(inner)-1]})
			default:
				n, err := strconv.Atoi(inner)
				if err != nil {
					return nil, fmt.Errorf("json path %q: bad index %q", p, inner)
				}
				toks = append(toks, pathTok{kind: 1, idx: n})
			}
		default:
			j := i
			for j < len(p) && p[j] != '.' && p[j] != '[' {
				j++
			}
			k := p[i:j]
			i = j
			if k == "*" {
				toks = append(toks, pathTok{kind: 2})
			} else {
				toks = append(toks, pathTok{kind: 0, key: k})
			}
		}
	}
	return toks, nil
}

func evalPath(v any, toks []pathTok) []any {
	if len(toks) == 0 {
		return []any{v}
	}
	t, rest := toks[0], toks[1:]
	var out []any
	switch t.kind {
	case 0:
		if m, ok := v.(map[string]any); ok {
			if c, ok := m[t.key]; ok {
				out = evalPath(c, rest)
			}
		}
	case 1:
		if a, ok := v.([]any); ok {
			i := t.idx
			if i < 0 {
				i += len(a)
			}
			if i >= 0 && i < len(a) {
				out = evalPath(a[i], rest)
			}
		}
	case 2:
		switch x := v.(type) {
		case []any:
			for _, c := range x {
				out = append(out, evalPath(c, rest)...)
			}
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				out = append(out, evalPath(x[k], rest)...)
			}
		}
	}
	return out
}

func parseJSON(b []byte) (any, error) {
	b = bytes.TrimPrefix(bytes.TrimSpace(b), []byte("\xef\xbb\xbf"))
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("response is not valid JSON: %v", err)
	}
	return v, nil
}

// scalarStrings flattens JSON values into trimmed strings (arrays are flattened, objects marshalled).
func scalarStrings(vals []any) []string {
	var out []string
	for _, v := range vals {
		switch x := v.(type) {
		case nil:
		case string:
			out = append(out, strings.TrimSpace(x))
		case json.Number:
			out = append(out, x.String())
		case bool:
			out = append(out, strconv.FormatBool(x))
		case []any:
			out = append(out, scalarStrings(x)...)
		default:
			b, _ := json.Marshal(x)
			out = append(out, string(b))
		}
	}
	return out
}

// ---- dates / numbers --------------------------------------------------------

var (
	dateYMDRe  = regexp.MustCompile(`(\d{4})\s*[-/.年]\s*(\d{1,2})\s*[-/.月]\s*(\d{1,2})`)
	dateCompRe = regexp.MustCompile(`^\d{8}$`)
	unixRe     = regexp.MustCompile(`^\d{10}(\d{3})?$`)
	numRe      = regexp.MustCompile(`-?\d+(?:\.\d+)?`)
	hmsRe      = regexp.MustCompile(`(\d+):(\d{2})(?::(\d{2}))?`)
)

var dateLayouts = []string{
	time.RFC3339, "Jan 2, 2006", "January 2, 2006", "2 Jan 2006", "02 Jan 2006", "2 January 2006",
	"Jan 2 2006", "January 2 2006", time.RFC1123, time.RFC1123Z, "Mon Jan 2 2006",
}

func ymd(y, m, d int) string {
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Year() != y || int(t.Month()) != m || t.Day() != d || y < 1000 {
		return ""
	}
	return t.Format("2006-01-02")
}

// normalizeDate converts many date notations to YYYY-MM-DD ("" when unparsable).
func normalizeDate(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if m := dateYMDRe.FindStringSubmatch(s); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		return ymd(y, mo, d)
	}
	if dateCompRe.MatchString(s) {
		y, _ := strconv.Atoi(s[:4])
		mo, _ := strconv.Atoi(s[4:6])
		d, _ := strconv.Atoi(s[6:])
		return ymd(y, mo, d)
	}
	if unixRe.MatchString(s) {
		n, _ := strconv.ParseInt(s, 10, 64)
		if len(s) == 13 {
			n /= 1000
		}
		return time.Unix(n, 0).UTC().Format("2006-01-02")
	}
	for _, l := range dateLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.Format("2006-01-02")
		}
	}
	return ""
}

func parseRuntime(s string) int {
	if m := hmsRe.FindStringSubmatch(s); m != nil {
		a, _ := strconv.Atoi(m[1])
		b, _ := strconv.Atoi(m[2])
		return a*60 + b
	}
	if m := numRe.FindString(s); m != "" {
		f, _ := strconv.ParseFloat(m, 64)
		return int(f)
	}
	return 0
}

func parseScore(s string) float64 {
	if m := numRe.FindString(s); m != "" {
		f, _ := strconv.ParseFloat(m, 64)
		return f
	}
	return 0
}
