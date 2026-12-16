package plugins

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Script limits.
const (
	MaxScriptBytes = 32 * 1024
	MaxScriptSteps = 10000
	MaxScriptLoop  = 200
	maxNesting     = 8
	maxExprDepth   = 40
)

type scriptError struct {
	line int
	err  error
}

func (e *scriptError) Error() string { return fmt.Sprintf("script line %d: %v", e.line, e.err) }
func (e *scriptError) Unwrap() error { return e.err }

func synErr(line int, format string, a ...any) error {
	return &scriptError{line: line, err: fmt.Errorf(format, a...)}
}

// ---- lexer ------------------------------------------------------------------

type tokKind int

const (
	tkIdent tokKind = iota + 1
	tkNum
	tkStr
	tkOp
)

type token struct {
	k tokKind
	s string
	n float64
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func lexLine(line string, lineNo int) ([]token, error) {
	var toks []token
	i := 0
	for i < len(line) {
		c := line[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == '#' || (c == '/' && i+1 < len(line) && line[i+1] == '/'):
			return toks, nil
		case isIdentStart(c):
			j := i + 1
			for j < len(line) && (isIdentStart(line[j]) || isDigit(line[j])) {
				j++
			}
			toks = append(toks, token{k: tkIdent, s: line[i:j]})
			i = j
		case isDigit(c):
			j := i
			for j < len(line) && (isDigit(line[j]) || line[j] == '.') {
				j++
			}
			f, err := strconv.ParseFloat(line[i:j], 64)
			if err != nil {
				return nil, synErr(lineNo, "bad number %q", line[i:j])
			}
			toks = append(toks, token{k: tkNum, n: f, s: line[i:j]})
			i = j
		case c == '"' || c == '\'':
			var b strings.Builder
			j := i + 1
			closed := false
			for j < len(line) {
				ch := line[j]
				if ch == c {
					closed = true
					j++
					break
				}
				if ch == '\\' && j+1 < len(line) {
					j++
					switch line[j] {
					case 'n':
						b.WriteByte('\n')
					case 't':
						b.WriteByte('\t')
					case 'r':
						b.WriteByte('\r')
					default:
						b.WriteByte(line[j])
					}
					j++
					continue
				}
				b.WriteByte(ch)
				j++
			}
			if !closed {
				return nil, synErr(lineNo, "unterminated string")
			}
			toks = append(toks, token{k: tkStr, s: b.String()})
			i = j
		case c == '`':
			j := strings.IndexByte(line[i+1:], '`')
			if j < 0 {
				return nil, synErr(lineNo, "unterminated raw string")
			}
			toks = append(toks, token{k: tkStr, s: line[i+1 : i+1+j]})
			i += j + 2
		default:
			if i+1 < len(line) {
				switch two := line[i : i+2]; two {
				case "==", "!=", "<=", ">=", "&&", "||":
					toks = append(toks, token{k: tkOp, s: two})
					i += 2
					continue
				}
			}
			if strings.IndexByte("!<>+=(),{}", c) < 0 {
				return nil, synErr(lineNo, "unexpected character %q", string(c))
			}
			toks = append(toks, token{k: tkOp, s: string(c)})
			i++
		}
	}
	return toks, nil
}

// ---- AST --------------------------------------------------------------------

type expr interface{}

type (
	litExpr  struct{ v any }
	varExpr  struct{ name string }
	callExpr struct {
		name string
		args []expr
	}
	unaryExpr struct {
		op string
		x  expr
	}
	binExpr struct {
		op   string
		l, r expr
	}
)

const (
	sLet = iota + 1
	sSet
	sAdd
	sIf
	sForeach
	sEmit
	sReturn
)

type stmt struct {
	kind int
	line int
	name string // variable / field name
	e    expr
	body []*stmt
	els  []*stmt
}

type program struct{ body []*stmt }

var funcArity = map[string][2]int{
	"fetch": {1, 1}, "json": {2, 2}, "jsonlist": {2, 2}, "regex": {2, 3}, "regexall": {2, 3},
	"trim": {1, 1}, "lower": {1, 1}, "upper": {1, 1}, "replace": {3, 3}, "split": {2, 2}, "join": {2, 2},
	"contains": {2, 2}, "hasprefix": {2, 2}, "hassuffix": {2, 2}, "default": {2, 2}, "urlescape": {1, 1},
	"number": {1, 1}, "date": {1, 1}, "len": {1, 1}, "first": {1, 1}, "abs_url": {2, 2},
}

var reserved = setOf("let", "set", "add", "if", "else", "foreach", "in", "emit", "emit_candidate", "return", "true", "false")

// ---- parser -----------------------------------------------------------------

type tparser struct {
	toks  []token
	pos   int
	line  int
	depth int
}

func (t *tparser) peek() *token {
	if t.pos < len(t.toks) {
		return &t.toks[t.pos]
	}
	return nil
}

func (t *tparser) isOp(s string) bool {
	p := t.peek()
	return p != nil && p.k == tkOp && p.s == s
}

func (t *tparser) expectOp(s string) error {
	if !t.isOp(s) {
		return synErr(t.line, "expected %q", s)
	}
	t.pos++
	return nil
}

func (t *tparser) atEnd() error {
	if t.pos < len(t.toks) {
		return synErr(t.line, "unexpected %q", t.toks[t.pos].s)
	}
	return nil
}

func (t *tparser) parseExpr() (expr, error) { return t.parseOr() }

func (t *tparser) parseOr() (expr, error) {
	l, err := t.parseAnd()
	for err == nil && t.isOp("||") {
		t.pos++
		var r expr
		if r, err = t.parseAnd(); err == nil {
			l = &binExpr{"||", l, r}
		}
	}
	return l, err
}

func (t *tparser) parseAnd() (expr, error) {
	l, err := t.parseCmp()
	for err == nil && t.isOp("&&") {
		t.pos++
		var r expr
		if r, err = t.parseCmp(); err == nil {
			l = &binExpr{"&&", l, r}
		}
	}
	return l, err
}

func (t *tparser) parseCmp() (expr, error) {
	l, err := t.parseAdd()
	if err != nil {
		return nil, err
	}
	if p := t.peek(); p != nil && p.k == tkOp {
		switch p.s {
		case "==", "!=", "<", ">", "<=", ">=":
			t.pos++
			r, err := t.parseAdd()
			if err != nil {
				return nil, err
			}
			return &binExpr{p.s, l, r}, nil
		}
	}
	return l, nil
}

func (t *tparser) parseAdd() (expr, error) {
	l, err := t.parseUnary()
	for err == nil && t.isOp("+") {
		t.pos++
		var r expr
		if r, err = t.parseUnary(); err == nil {
			l = &binExpr{"+", l, r}
		}
	}
	return l, err
}

func (t *tparser) parseUnary() (expr, error) {
	t.depth++
	defer func() { t.depth-- }()
	if t.depth > maxExprDepth {
		return nil, synErr(t.line, "expression nested too deeply")
	}
	if t.isOp("!") {
		t.pos++
		x, err := t.parseUnary()
		if err != nil {
			return nil, err
		}
		return &unaryExpr{"!", x}, nil
	}
	return t.parsePrimary()
}

func (t *tparser) parsePrimary() (expr, error) {
	p := t.peek()
	if p == nil {
		return nil, synErr(t.line, "unexpected end of line, expression expected")
	}
	t.pos++
	switch p.k {
	case tkStr:
		return &litExpr{p.s}, nil
	case tkNum:
		return &litExpr{p.n}, nil
	case tkIdent:
		switch p.s {
		case "true":
			return &litExpr{true}, nil
		case "false":
			return &litExpr{false}, nil
		}
		if t.isOp("(") {
			t.pos++
			ar, ok := funcArity[p.s]
			if !ok {
				return nil, synErr(t.line, "unknown function %q", p.s)
			}
			var args []expr
			if !t.isOp(")") {
				for {
					a, err := t.parseExpr()
					if err != nil {
						return nil, err
					}
					args = append(args, a)
					if t.isOp(",") {
						t.pos++
						continue
					}
					break
				}
			}
			if err := t.expectOp(")"); err != nil {
				return nil, err
			}
			if len(args) < ar[0] || len(args) > ar[1] {
				return nil, synErr(t.line, "%s() takes %d..%d arguments, got %d", p.s, ar[0], ar[1], len(args))
			}
			return &callExpr{p.s, args}, nil
		}
		if reserved[p.s] {
			return nil, synErr(t.line, "unexpected keyword %q", p.s)
		}
		return &varExpr{p.s}, nil
	case tkOp:
		if p.s == "(" {
			x, err := t.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := t.expectOp(")"); err != nil {
				return nil, err
			}
			return x, nil
		}
	}
	return nil, synErr(t.line, "unexpected %q", p.s)
}

type progParser struct {
	lines     []string
	i         int
	closeToks []token
	closeLine int
}

// parseProgram parses the rule DSL.
func parseProgram(src string) (*program, error) {
	if len(src) > MaxScriptBytes {
		return nil, fmt.Errorf("script too large (%d bytes, max %d)", len(src), MaxScriptBytes)
	}
	p := &progParser{lines: strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")}
	body, err := p.block(0)
	if err != nil {
		return nil, err
	}
	return &program{body: body}, nil
}

func (p *progParser) block(depth int) ([]*stmt, error) {
	var out []*stmt
	for p.i < len(p.lines) {
		lineNo := p.i + 1
		toks, err := lexLine(p.lines[p.i], lineNo)
		p.i++
		if err != nil {
			return nil, err
		}
		if len(toks) == 0 {
			continue
		}
		first := toks[0]
		if first.k == tkOp && first.s == "}" {
			if depth == 0 {
				return nil, synErr(lineNo, "unexpected }")
			}
			p.closeToks, p.closeLine = toks, lineNo
			return out, nil
		}
		if first.k != tkIdent {
			return nil, synErr(lineNo, "statement must start with a keyword")
		}
		tp := &tparser{toks: toks, pos: 1, line: lineNo}
		switch first.s {
		case "let", "set", "add":
			n := tp.peek()
			if n == nil || n.k != tkIdent {
				return nil, synErr(lineNo, "%s: name expected", first.s)
			}
			tp.pos++
			if first.s == "let" && reserved[n.s] {
				return nil, synErr(lineNo, "%q is a reserved word", n.s)
			}
			if first.s != "let" && !movieFields[n.s] {
				return nil, synErr(lineNo, "unknown field %q", n.s)
			}
			if err := tp.expectOp("="); err != nil {
				return nil, err
			}
			e, err := tp.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := tp.atEnd(); err != nil {
				return nil, err
			}
			kind := map[string]int{"let": sLet, "set": sSet, "add": sAdd}[first.s]
			out = append(out, &stmt{kind: kind, line: lineNo, name: n.s, e: e})
		case "emit", "emit_candidate", "return":
			if err := tp.atEnd(); err != nil {
				return nil, err
			}
			kind := sEmit
			if first.s == "return" {
				kind = sReturn
			}
			out = append(out, &stmt{kind: kind, line: lineNo})
		case "if":
			if depth+1 > maxNesting {
				return nil, synErr(lineNo, "blocks nested deeper than %d", maxNesting)
			}
			s, err := p.parseIf(toks, 1, lineNo, depth)
			if err != nil {
				return nil, err
			}
			out = append(out, s)
		case "foreach":
			if depth+1 > maxNesting {
				return nil, synErr(lineNo, "blocks nested deeper than %d", maxNesting)
			}
			v := tp.peek()
			if v == nil || v.k != tkIdent || reserved[v.s] {
				return nil, synErr(lineNo, "foreach: variable name expected")
			}
			tp.pos++
			if in := tp.peek(); in == nil || in.k != tkIdent || in.s != "in" {
				return nil, synErr(lineNo, "foreach: expected 'in'")
			}
			tp.pos++
			e, err := tp.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := tp.expectOp("{"); err != nil {
				return nil, err
			}
			if err := tp.atEnd(); err != nil {
				return nil, err
			}
			body, err := p.block(depth + 1)
			if err != nil {
				return nil, err
			}
			if len(p.closeToks) != 1 {
				return nil, synErr(p.closeLine, "unexpected tokens after }")
			}
			out = append(out, &stmt{kind: sForeach, line: lineNo, name: v.s, e: e, body: body})
		case "else":
			return nil, synErr(lineNo, "'else' without matching if")
		default:
			return nil, synErr(lineNo, "unknown statement %q", first.s)
		}
	}
	if depth > 0 {
		return nil, synErr(len(p.lines), "missing }")
	}
	return out, nil
}

// parseIf parses `if expr {` starting at toks[pos] (after the "if" keyword).
func (p *progParser) parseIf(toks []token, pos, lineNo, depth int) (*stmt, error) {
	tp := &tparser{toks: toks, pos: pos, line: lineNo}
	cond, err := tp.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := tp.expectOp("{"); err != nil {
		return nil, err
	}
	if err := tp.atEnd(); err != nil {
		return nil, err
	}
	body, err := p.block(depth + 1)
	if err != nil {
		return nil, err
	}
	s := &stmt{kind: sIf, line: lineNo, e: cond, body: body}
	cl, closeLine := p.closeToks, p.closeLine
	if len(cl) == 1 {
		return s, nil
	}
	if cl[1].k != tkIdent || cl[1].s != "else" {
		return nil, synErr(closeLine, "unexpected %q after }", cl[1].s)
	}
	if len(cl) == 3 && cl[2].k == tkOp && cl[2].s == "{" {
		s.els, err = p.block(depth + 1)
		if err != nil {
			return nil, err
		}
		if len(p.closeToks) != 1 {
			return nil, synErr(p.closeLine, "unexpected tokens after }")
		}
		return s, nil
	}
	if len(cl) > 2 && cl[2].k == tkIdent && cl[2].s == "if" {
		nested, err := p.parseIf(cl, 3, closeLine, depth)
		if err != nil {
			return nil, err
		}
		s.els = []*stmt{nested}
		return s, nil
	}
	return nil, synErr(closeLine, "malformed else")
}

var errStop = errors.New("stop")
