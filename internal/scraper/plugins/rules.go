package plugins

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var movieFields = setOf("id", "number", "title", "summary", "director", "actors", "maker", "label", "series",
	"genres", "tags", "release_date", "runtime", "score", "cover_url", "thumb_url", "poster_url",
	"extra_fanart", "trailer_url", "homepage")

var candidateFields = setOf("id", "number", "title", "actors", "release_date", "score", "cover_url",
	"thumb_url", "poster_url", "homepage")

var listFields = setOf("actors", "genres", "tags", "extra_fanart")

var filterNames = setOf("trim", "lower", "upper", "date")

func setOf(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

const (
	maxRegexLen    = 500
	maxRegexMatch  = 200
	maxSearchHits  = 50
	listValueLimit = 200
)

type rule struct {
	kind    string // json | regex | const | tpl
	toks    []pathTok
	re      *regexp.Regexp
	group   int
	text    string
	filters []string
}

func parseRule(spec string) (*rule, error) {
	spec = strings.TrimSpace(spec)
	i := strings.IndexByte(spec, ':')
	if i <= 0 {
		return nil, fmt.Errorf("rule %q: expected json:/regex:/const:/tpl: prefix", spec)
	}
	r := &rule{kind: strings.ToLower(strings.TrimSpace(spec[:i]))}
	body := spec[i+1:]
	segs := strings.Split(body, "|")
	for len(segs) > 1 {
		last := strings.ToLower(strings.TrimSpace(segs[len(segs)-1]))
		if !filterNames[last] {
			break
		}
		r.filters = append([]string{last}, r.filters...)
		segs = segs[:len(segs)-1]
	}
	body = strings.Join(segs, "|")
	var err error
	switch r.kind {
	case "json":
		if r.toks, err = parsePath(body); err != nil {
			return nil, err
		}
	case "regex":
		pat, group := body, -1
		if j := strings.LastIndexByte(body, '|'); j >= 0 {
			if g, e := strconv.Atoi(strings.TrimSpace(body[j+1:])); e == nil {
				pat, group = body[:j], g
			}
		}
		if pat == "" || len(pat) > maxRegexLen {
			return nil, fmt.Errorf("regex rule: pattern must be 1..%d chars", maxRegexLen)
		}
		if r.re, err = regexp.Compile(pat); err != nil {
			return nil, fmt.Errorf("regex rule: %v", err)
		}
		if group < 0 {
			group = min(1, r.re.NumSubexp())
		}
		if group > r.re.NumSubexp() {
			return nil, fmt.Errorf("regex rule: group %d does not exist", group)
		}
		r.group = group
	case "const", "tpl":
		r.text = strings.TrimSpace(body)
		if r.kind == "tpl" {
			if e := checkTemplate(r.text, allNames(r.text)...); e != nil {
				return nil, fmt.Errorf("tpl rule: %v", e)
			}
		}
	default:
		return nil, fmt.Errorf("rule %q: unknown kind %q", spec, r.kind)
	}
	return r, nil
}

func allNames(t string) []string {
	var out []string
	for _, m := range placeholderRe.FindAllStringSubmatch(t, -1) {
		out = append(out, strings.ToLower(m[1]))
	}
	return out
}

func applyFilter(f, s string) string {
	switch f {
	case "trim":
		return strings.TrimSpace(s)
	case "lower":
		return strings.ToLower(s)
	case "upper":
		return strings.ToUpper(s)
	case "date":
		return normalizeDate(s)
	}
	return s
}

// evalCtx is the data a rule set runs against.
type evalCtx struct {
	raw    string // raw text for regex rules
	parsed bool
	docV   any
	docErr error
	vars   map[string]string
}

func (c *evalCtx) doc() (any, error) {
	if !c.parsed {
		c.docV, c.docErr = parseJSON([]byte(c.raw))
		c.parsed = true
	}
	return c.docV, c.docErr
}

func (r *rule) eval(c *evalCtx, list bool, resolve func(string) string) ([]string, error) {
	var out []string
	switch r.kind {
	case "json":
		doc, err := c.doc()
		if err != nil {
			return nil, err
		}
		out = scalarStrings(evalPath(doc, r.toks))
	case "regex":
		n := 1
		if list {
			n = maxRegexMatch
		}
		for _, m := range r.re.FindAllStringSubmatch(c.raw, n) {
			out = append(out, m[r.group])
		}
	case "const":
		out = []string{r.text}
	case "tpl":
		out = []string{renderRaw(r.text, tplVars(r.text, resolve))}
	}
	for i, v := range out {
		for _, f := range r.filters {
			v = applyFilter(f, v)
		}
		out[i] = v
	}
	return out, nil
}

func tplVars(t string, resolve func(string) string) map[string]string {
	m := map[string]string{}
	for _, n := range allNames(t) {
		m[n] = resolve(n)
	}
	return m
}

type ruleSet struct {
	rules map[string]*rule
	order []string
}

func newRuleSet(spec map[string]string, allowed map[string]bool) (*ruleSet, error) {
	rs := &ruleSet{rules: map[string]*rule{}}
	for f, s := range spec {
		f = strings.ToLower(strings.TrimSpace(f))
		if !allowed[f] {
			return nil, fmt.Errorf("unsupported field %q", f)
		}
		r, err := parseRule(s)
		if err != nil {
			return nil, fmt.Errorf("field %s: %v", f, err)
		}
		rs.rules[f] = r
		rs.order = append(rs.order, f)
	}
	sort.Strings(rs.order)
	return rs, nil
}

func cleanValues(vals []string, list bool) []string {
	var out []string
	seen := map[string]bool{}
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v == "" || (list && seen[v]) {
			continue
		}
		seen[v] = true
		out = append(out, v)
		if list && len(out) >= listValueLimit {
			break
		}
	}
	return out
}

// eval runs every rule; tpl rules may reference other fields (cycles are errors).
func (rs *ruleSet) eval(c *evalCtx) (map[string][]string, error) {
	out := map[string][]string{}
	state := map[string]int{}
	var firstErr error
	setErr := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}
	var get func(name string) []string
	get = func(name string) []string {
		switch state[name] {
		case 2:
			return out[name]
		case 1:
			setErr(fmt.Errorf("rule cycle at field %q", name))
			return nil
		}
		r, ok := rs.rules[name]
		if !ok {
			return nil
		}
		state[name] = 1
		vals, err := r.eval(c, listFields[name], func(n string) string {
			if _, ok := rs.rules[n]; ok {
				return strings.Join(get(n), ", ")
			}
			return c.vars[n]
		})
		if err != nil {
			setErr(fmt.Errorf("field %s: %w", name, err))
		}
		vals = cleanValues(vals, listFields[name])
		out[name] = vals
		state[name] = 2
		return vals
	}
	for _, n := range rs.order {
		get(n)
	}
	return out, firstErr
}

func marshalString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
