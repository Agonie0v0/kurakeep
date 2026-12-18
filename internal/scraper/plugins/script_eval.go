package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxListLen     = 5000
	maxFieldValues = 500
	maxValueLen    = 4 << 20
	maxMemBudget   = 64 << 20
	maxCandidates  = 50
	jsonCacheLimit = 8
)

// jsonNode is a parsed JSON object/array handed around by json()/jsonlist().
type jsonNode struct{ v any }

type runResult struct {
	candidates []map[string][]string
	movie      map[string][]string
	baseURL    string
}

type interp struct {
	prog      *program
	se        *session
	mode      string
	vars      map[string]any
	fields    map[string][]string
	steps     int
	mem       int
	cands     []map[string][]string
	movie     map[string][]string
	re        map[string]*regexp.Regexp
	jsonCache map[string]any
}

// run executes the program in "search" or "detail" mode.
func (p *program) run(se *session, mode string, vars map[string]any) (*runResult, error) {
	in := &interp{
		prog: p, se: se, mode: mode, vars: map[string]any{"mode": mode},
		fields: map[string][]string{}, re: map[string]*regexp.Regexp{}, jsonCache: map[string]any{},
	}
	for k, v := range vars {
		in.vars[k] = v
	}
	err := in.execBlock(p.body)
	if err != nil && !errors.Is(err, errStop) {
		return nil, err
	}
	if mode == "detail" && in.movie == nil && len(in.fields) > 0 {
		in.movie = in.fields
	}
	return &runResult{candidates: in.cands, movie: in.movie, baseURL: se.lastURL}, nil
}

func (in *interp) tick() error {
	in.steps++
	if in.steps > MaxScriptSteps {
		return fmt.Errorf("%w (max %d)", ErrStepLimit, MaxScriptSteps)
	}
	if in.steps&63 == 0 {
		return in.se.ctx.Err()
	}
	return nil
}

func (in *interp) wrap(line int, err error) error {
	var se *scriptError
	if err == nil || errors.Is(err, errStop) || errors.As(err, &se) {
		return err
	}
	return &scriptError{line: line, err: err}
}

func (in *interp) execBlock(list []*stmt) error {
	for _, s := range list {
		if err := in.exec(s); err != nil {
			return err
		}
	}
	return nil
}

func (in *interp) exec(s *stmt) error {
	if err := in.tick(); err != nil {
		return in.wrap(s.line, err)
	}
	switch s.kind {
	case sLet, sSet, sAdd:
		v, err := in.eval(s.e)
		if err != nil {
			return in.wrap(s.line, err)
		}
		switch s.kind {
		case sLet:
			in.vars[s.name] = v
		case sSet:
			vals := toStrList(v)
			if len(vals) > maxFieldValues {
				return in.wrap(s.line, fmt.Errorf("field %q value limit exceeded (max %d)", s.name, maxFieldValues))
			}
			added := 0
			for _, item := range vals {
				if len(item) > maxValueLen {
					return in.wrap(s.line, fmt.Errorf("value too large (max %d bytes)", maxValueLen))
				}
				if len(item) > maxMemBudget-in.mem-added {
					return in.wrap(s.line, errors.New("script memory budget exceeded"))
				}
				added += len(item)
			}
			in.mem += added
			in.fields[s.name] = vals
		case sAdd:
			vals := toStrList(v)
			cur := in.fields[s.name]
			if len(cur)+len(vals) > maxFieldValues {
				return in.wrap(s.line, fmt.Errorf("field %q value limit exceeded (max %d)", s.name, maxFieldValues))
			}
			added := 0
			for _, item := range vals {
				if len(item) > maxMemBudget-in.mem-added {
					return in.wrap(s.line, errors.New("script memory budget exceeded"))
				}
				added += len(item)
			}
			in.mem += added
			in.fields[s.name] = append(cur, vals...)
		}
	case sIf:
		c, err := in.eval(s.e)
		if err != nil {
			return in.wrap(s.line, err)
		}
		if truthy(c) {
			return in.execBlock(s.body)
		}
		return in.execBlock(s.els)
	case sForeach:
		lv, err := in.eval(s.e)
		if err != nil {
			return in.wrap(s.line, err)
		}
		items := toList(lv)
		if len(items) > MaxScriptLoop {
			items = items[:MaxScriptLoop]
		}
		for _, it := range items {
			if err := in.tick(); err != nil {
				return in.wrap(s.line, err)
			}
			in.vars[s.name] = it
			if err := in.execBlock(s.body); err != nil {
				return err
			}
		}
	case sEmit:
		if in.mode == "search" {
			if len(in.cands) < maxCandidates {
				in.cands = append(in.cands, in.fields)
			}
			in.fields = map[string][]string{}
			return nil
		}
		in.movie = in.fields
		return errStop
	case sReturn:
		if in.mode == "detail" {
			in.movie = in.fields
		}
		return errStop
	}
	return nil
}

// ---- values -----------------------------------------------------------------

func toStr(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, toStr(e))
		}
		return strings.Join(parts, ", ")
	case *jsonNode:
		return marshalString(x.v)
	}
	return fmt.Sprint(v)
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case float64:
		return x != 0
	case bool:
		return x
	case []any:
		return len(x) > 0
	}
	return true
}

func toList(v any) []any {
	switch x := v.(type) {
	case []any:
		return x
	case nil:
		return nil
	case string:
		if x == "" {
			return nil
		}
	case *jsonNode:
		if a, ok := x.v.([]any); ok {
			out := make([]any, 0, len(a))
			for _, e := range a {
				if jv := jsonValue(e); jv != nil {
					out = append(out, jv)
				}
			}
			return out
		}
	}
	return []any{v}
}

func toStrList(v any) []string {
	var out []string
	for _, e := range toList(v) {
		if l, ok := e.([]any); ok {
			out = append(out, toStrList(l)...)
			continue
		}
		if s := strings.TrimSpace(toStr(e)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return 0, false
}

func compareValues(a, b any) int {
	_, aNum := a.(float64)
	_, bNum := b.(float64)
	if aNum || bNum {
		fa, ok1 := toFloat(a)
		fb, ok2 := toFloat(b)
		if ok1 && ok2 {
			switch {
			case fa < fb:
				return -1
			case fa > fb:
				return 1
			}
			return 0
		}
	}
	return strings.Compare(toStr(a), toStr(b))
}

func jsonValue(r any) any {
	switch x := r.(type) {
	case nil:
		return nil
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	}
	return &jsonNode{r}
}

func (in *interp) reserve(n int) error {
	if n < 0 || n > maxValueLen {
		return fmt.Errorf("value too large (max %d bytes)", maxValueLen)
	}
	if n > maxMemBudget-in.mem {
		return errors.New("script memory budget exceeded")
	}
	in.mem += n
	return nil
}

// budget accounts for script-produced strings.
func (in *interp) budget(s string) (string, error) {
	if err := in.reserve(len(s)); err != nil {
		return "", err
	}
	return s, nil
}

func (in *interp) jsonDoc(v any) (any, error) {
	switch x := v.(type) {
	case *jsonNode:
		return x.v, nil
	case string:
		if d, ok := in.jsonCache[x]; ok {
			return d, nil
		}
		d, err := parseJSON([]byte(x))
		if err != nil {
			return nil, err
		}
		if len(in.jsonCache) >= jsonCacheLimit {
			in.jsonCache = map[string]any{}
		}
		in.jsonCache[x] = d
		return d, nil
	}
	return in.jsonDoc(toStr(v))
}

func (in *interp) compileRe(pat string) (*regexp.Regexp, error) {
	if re, ok := in.re[pat]; ok {
		return re, nil
	}
	if len(pat) > maxRegexLen {
		return nil, fmt.Errorf("regex too long (max %d)", maxRegexLen)
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil, fmt.Errorf("bad regex: %v", err)
	}
	in.re[pat] = re
	return re, nil
}

// ---- evaluation -------------------------------------------------------------

func (in *interp) eval(e expr) (any, error) {
	if err := in.tick(); err != nil {
		return nil, err
	}
	switch x := e.(type) {
	case *litExpr:
		return x.v, nil
	case *varExpr:
		v, ok := in.vars[x.name]
		if !ok {
			return nil, fmt.Errorf("undefined variable %q", x.name)
		}
		return v, nil
	case *unaryExpr:
		v, err := in.eval(x.x)
		if err != nil {
			return nil, err
		}
		return !truthy(v), nil
	case *binExpr:
		return in.evalBin(x)
	case *callExpr:
		args := make([]any, len(x.args))
		for i, a := range x.args {
			v, err := in.eval(a)
			if err != nil {
				return nil, err
			}
			args[i] = v
		}
		v, err := in.call(x.name, args)
		if err != nil {
			return nil, fmt.Errorf("%s(): %w", x.name, err)
		}
		return v, nil
	}
	return nil, errors.New("bad expression")
}

func (in *interp) evalBin(x *binExpr) (any, error) {
	l, err := in.eval(x.l)
	if err != nil {
		return nil, err
	}
	switch x.op {
	case "&&":
		if !truthy(l) {
			return false, nil
		}
		r, err := in.eval(x.r)
		return err == nil && truthy(r), err
	case "||":
		if truthy(l) {
			return true, nil
		}
		r, err := in.eval(x.r)
		return err == nil && truthy(r), err
	}
	r, err := in.eval(x.r)
	if err != nil {
		return nil, err
	}
	switch x.op {
	case "+":
		if fl, ok := l.(float64); ok {
			if fr, ok := r.(float64); ok {
				return fl + fr, nil
			}
		}
		ls, rs := toStr(l), toStr(r)
		if len(ls) > maxValueLen || len(rs) > maxValueLen-len(ls) {
			return nil, fmt.Errorf("value too large (max %d bytes)", maxValueLen)
		}
		if err := in.reserve(len(ls) + len(rs)); err != nil {
			return nil, err
		}
		return ls + rs, nil
	case "==":
		return compareValues(l, r) == 0, nil
	case "!=":
		return compareValues(l, r) != 0, nil
	case "<":
		return compareValues(l, r) < 0, nil
	case ">":
		return compareValues(l, r) > 0, nil
	case "<=":
		return compareValues(l, r) <= 0, nil
	case ">=":
		return compareValues(l, r) >= 0, nil
	}
	return nil, fmt.Errorf("bad operator %q", x.op)
}

func (in *interp) call(name string, a []any) (any, error) {
	s := func(i int) string { return toStr(a[i]) }
	switch name {
	case "fetch":
		resp, err := in.se.do("GET", s(0), "")
		if err != nil {
			return nil, err
		}
		return string(resp.Body), nil
	case "json", "jsonlist":
		doc, err := in.jsonDoc(a[0])
		if err != nil {
			return nil, err
		}
		toks, err := parsePath(s(1))
		if err != nil {
			return nil, err
		}
		res := evalPath(doc, toks)
		if name == "json" {
			for _, r := range res {
				if v := jsonValue(r); v != nil {
					return v, nil
				}
			}
			return "", nil
		}
		if len(res) == 1 {
			if arr, ok := res[0].([]any); ok {
				res = arr
			}
		}
		out := []any{}
		for _, r := range res {
			if v := jsonValue(r); v != nil && len(out) < maxListLen {
				out = append(out, v)
			}
		}
		return out, nil
	case "regex", "regexall":
		re, err := in.compileRe(s(1))
		if err != nil {
			return nil, err
		}
		group := min(1, re.NumSubexp())
		if len(a) == 3 {
			f, ok := toFloat(a[2])
			if !ok || f < 0 || int(f) > re.NumSubexp() {
				return nil, errors.New("invalid group")
			}
			group = int(f)
		}
		if name == "regex" {
			if m := re.FindStringSubmatch(s(0)); m != nil {
				return m[group], nil
			}
			return "", nil
		}
		out := []any{}
		for _, m := range re.FindAllStringSubmatch(s(0), maxRegexMatch) {
			out = append(out, m[group])
		}
		return out, nil
	case "trim":
		return strings.TrimSpace(s(0)), nil
	case "lower":
		return strings.ToLower(s(0)), nil
	case "upper":
		return strings.ToUpper(s(0)), nil
	case "replace":
		src, old, nw := s(0), s(1), s(2)
		if old == "" {
			return src, nil
		}
		cnt := strings.Count(src, old)
		if cnt == 0 {
			return src, nil
		}
		baseLen := len(src) - cnt*len(old)
		outLen := baseLen
		if len(nw) > 0 {
			if cnt > (maxValueLen-baseLen)/len(nw) {
				return nil, fmt.Errorf("value too large (max %d bytes)", maxValueLen)
			}
			outLen += cnt * len(nw)
		}
		if err := in.reserve(outLen); err != nil {
			return nil, err
		}
		return strings.ReplaceAll(src, old, nw), nil
	case "split":
		src, sep := s(0), s(1)
		if src == "" {
			return []any{}, nil
		}
		parts := strings.SplitN(src, sep, maxListLen+1)
		if len(parts) > maxListLen {
			parts = parts[:maxListLen]
		}
		totalLen := 0
		for _, p := range parts {
			if len(p) > maxValueLen {
				return nil, fmt.Errorf("value too large (max %d bytes)", maxValueLen)
			}
			totalLen += len(p)
		}
		if err := in.reserve(totalLen); err != nil {
			return nil, err
		}
		out := make([]any, 0, len(parts))
		for _, p := range parts {
			out = append(out, p)
		}
		return out, nil
	case "join":
		sep := s(1)
		rawList := toList(a[0])
		if len(rawList) == 0 {
			return "", nil
		}
		parts := make([]string, 0, min(len(rawList), maxListLen))
		totalLen := 0
		sepLen := len(sep)
		for i, e := range rawList {
			if i > 0 {
				if sepLen > maxValueLen-totalLen {
					return nil, fmt.Errorf("value too large (max %d bytes)", maxValueLen)
				}
				totalLen += sepLen
			}
			ps := toStr(e)
			if len(ps) > maxValueLen-totalLen {
				return nil, fmt.Errorf("value too large (max %d bytes)", maxValueLen)
			}
			totalLen += len(ps)
			parts = append(parts, ps)
		}
		if err := in.reserve(totalLen); err != nil {
			return nil, err
		}
		return strings.Join(parts, sep), nil
	case "contains":
		if l, ok := a[0].([]any); ok {
			for _, e := range l {
				if compareValues(e, a[1]) == 0 {
					return true, nil
				}
			}
			return false, nil
		}
		return strings.Contains(s(0), s(1)), nil
	case "hasprefix":
		return strings.HasPrefix(s(0), s(1)), nil
	case "hassuffix":
		return strings.HasSuffix(s(0), s(1)), nil
	case "default":
		if truthy(a[0]) {
			return a[0], nil
		}
		return a[1], nil
	case "urlescape":
		src := s(0)
		if err := in.reserve(escapedQueryLen(src)); err != nil {
			return nil, err
		}
		return url.QueryEscape(src), nil
	case "number":
		if f, ok := toFloat(a[0]); ok {
			return f, nil
		}
		return parseScore(s(0)), nil
	case "date":
		return normalizeDate(s(0)), nil
	case "len":
		switch x := a[0].(type) {
		case []any:
			return float64(len(x)), nil
		case *jsonNode:
			return float64(len(toList(x))), nil
		}
		return float64(len([]rune(s(0)))), nil
	case "first":
		if l := toList(a[0]); len(l) > 0 {
			return l[0], nil
		}
		return "", nil
	case "abs_url":
		return absURL(s(0), s(1)), nil
	}
	return nil, fmt.Errorf("unknown function %q", name)
}

// absURL resolves ref against base; returns "" for non-http(s) results.
func absURL(base, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if !r.IsAbs() {
		b, err := url.Parse(strings.TrimSpace(base))
		if err != nil || !b.IsAbs() {
			return ""
		}
		r = b.ResolveReference(r)
	}
	if r.Scheme != "http" && r.Scheme != "https" {
		return ""
	}
	return r.String()
}

func escapedQueryLen(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' || c == ' ':
			n++
		default:
			n += 3
		}
	}
	return n
}
