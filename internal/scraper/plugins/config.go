package plugins

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/scraper/providers"
)

// Plugin types.
const (
	TypeJSONRule   = "json_rule"
	TypeScriptRule = "script_rule"
)

// Limits and defaults.
const (
	DefaultMaxBytes    int64 = 1 << 20
	MaxBytesLimit      int64 = 8 << 20
	DefaultTimeoutSec        = 15
	MaxTimeoutSec            = 60
	DefaultMaxRequests       = 10
	MaxRequestsLimit         = 20
)

// Config describes one custom plugin. All fields are JSON (snake_case) serialisable.
type Config struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`    // json_rule | script_rule
	Enabled bool   `json:"enabled"` // informational: New does not look at it, callers filter

	// AllowedDomains is the strict host allowlist: a request host must equal one of the
	// entries or be a subdomain of one. Must not be empty.
	AllowedDomains []string `json:"allowed_domains"`
	// AllowPrivateHosts (tests / self-hosted only, default false) permits loopback/private
	// hosts, but only when the host itself is listed literally in AllowedDomains.
	AllowPrivateHosts bool `json:"allow_private_hosts,omitempty"`

	// SearchURL template; placeholders {{number}} {{canonical}} {{alias}} {{text}} {{api_key}} {{api_secret}}.
	SearchURL string `json:"search_url,omitempty"`
	// DetailURL template; placeholders {{id}} {{api_key}} {{api_secret}}.
	DetailURL string `json:"detail_url,omitempty"`
	// Method is GET (default) or POST. Body is the optional POST body template
	// (placeholders are form-escaped).
	Method  string            `json:"method,omitempty"`
	Body    string            `json:"body,omitempty"`
	Headers map[string]string `json:"headers,omitempty"` // values may use {{api_key}} / {{api_secret}}

	// json_rule: Movie field -> rule, see package doc.
	Rules       map[string]string `json:"rules,omitempty"`
	ResultsPath string            `json:"results_path,omitempty"` // JSON path of the hit list in a search response
	SearchRules map[string]string `json:"search_rules,omitempty"` // candidate field -> rule (relative to a hit)

	// script_rule: program in the rule DSL, see package doc.
	Script string `json:"script,omitempty"`

	TimeoutSec  int   `json:"timeout_sec,omitempty"`  // per request, default 15, max 60
	MaxBytes    int64 `json:"max_bytes,omitempty"`    // response cap, default 1MiB, max 8MiB
	MaxRequests int   `json:"max_requests,omitempty"` // per Search/GetMovie call, default 10, max 20
}

var (
	idRe          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$`)
	placeholderRe = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}`)
)

var (
	searchPlaceholders = []string{"number", "canonical", "alias", "text", "api_key", "api_secret"}
	detailPlaceholders = []string{"id", "api_key", "api_secret"}
	headerPlaceholders = []string{"api_key", "api_secret"}
)

var forbiddenHeaders = map[string]bool{
	"host": true, "content-length": true, "transfer-encoding": true, "connection": true,
}

type compiled struct {
	cfg         Config
	id          string
	method      string
	al          *allowlist
	timeout     time.Duration
	maxBytes    int64
	maxReq      int
	detailRules *ruleSet
	searchRules *ruleSet
	resultsPath []pathTok
	script      *program
	detailRe    *regexp.Regexp
	idInQuery   bool
}

// Validate checks a configuration without building a provider.
func Validate(cfg Config) error {
	_, err := compile(cfg, providers.Options{})
	return err
}

func compile(cfg Config, opts providers.Options) (*compiled, error) {
	id := strings.TrimSpace(cfg.ID)
	if id == "" {
		id = strings.TrimSpace(cfg.Name)
	}
	if !idRe.MatchString(id) {
		return nil, fmt.Errorf("plugin: invalid id %q (use letters, digits, _ . -; max 40)", id)
	}
	c := &compiled{cfg: cfg, id: id}
	fail := func(format string, a ...any) (*compiled, error) {
		return nil, fmt.Errorf("plugin %s: %s", id, fmt.Sprintf(format, a...))
	}
	switch cfg.Type {
	case TypeJSONRule, TypeScriptRule:
	default:
		return fail("type must be %q or %q, got %q", TypeJSONRule, TypeScriptRule, cfg.Type)
	}
	al, err := newAllowlist(cfg.AllowedDomains, cfg.AllowPrivateHosts)
	if err != nil {
		return fail("%v", err)
	}
	c.al = al

	switch strings.ToUpper(strings.TrimSpace(cfg.Method)) {
	case "", "GET":
		c.method = "GET"
	case "POST":
		c.method = "POST"
	default:
		return fail("unsupported method %q (GET or POST)", cfg.Method)
	}

	switch {
	case cfg.TimeoutSec < 0 || cfg.TimeoutSec > MaxTimeoutSec:
		return fail("timeout_sec must be within 1..%d", MaxTimeoutSec)
	case cfg.TimeoutSec > 0:
		c.timeout = time.Duration(cfg.TimeoutSec) * time.Second
	case opts.TimeoutSec > 0:
		c.timeout = time.Duration(min(opts.TimeoutSec, MaxTimeoutSec)) * time.Second
	default:
		c.timeout = DefaultTimeoutSec * time.Second
	}
	if _, err := validateProxy(opts.ProxyURL); err != nil {
		return fail("%v", err)
	}
	switch {
	case cfg.MaxBytes < 0 || cfg.MaxBytes > MaxBytesLimit:
		return fail("max_bytes must be within 1..%d", MaxBytesLimit)
	case cfg.MaxBytes > 0:
		c.maxBytes = cfg.MaxBytes
	case opts.MaxBytes > 0:
		c.maxBytes = min(opts.MaxBytes, MaxBytesLimit)
	default:
		c.maxBytes = DefaultMaxBytes
	}
	switch {
	case cfg.MaxRequests < 0 || cfg.MaxRequests > MaxRequestsLimit:
		return fail("max_requests must be within 1..%d", MaxRequestsLimit)
	case cfg.MaxRequests == 0:
		c.maxReq = DefaultMaxRequests
	default:
		c.maxReq = cfg.MaxRequests
	}

	for k, v := range cfg.Headers {
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, " \t\r\n:") || strings.ContainsAny(v, "\r\n") {
			return fail("invalid header %q", k)
		}
		if forbiddenHeaders[strings.ToLower(k)] {
			return fail("header %q is not allowed", k)
		}
		if err := checkTemplate(v, headerPlaceholders...); err != nil {
			return fail("header %q: %v", k, err)
		}
	}
	if err := checkTemplate(cfg.Body, searchPlaceholders...); err != nil {
		return fail("body: %v", err)
	}
	if err := c.checkURLTemplate("search_url", cfg.SearchURL, searchPlaceholders); err != nil {
		return fail("%v", err)
	}
	if err := c.checkURLTemplate("detail_url", cfg.DetailURL, detailPlaceholders); err != nil {
		return fail("%v", err)
	}

	if cfg.Type == TypeScriptRule {
		if strings.TrimSpace(cfg.Script) == "" {
			return fail("script must not be empty")
		}
		prog, err := parseProgram(cfg.Script)
		if err != nil {
			return fail("%v", err)
		}
		c.script = prog
		return c, nil
	}

	// json_rule
	if strings.TrimSpace(cfg.DetailURL) == "" {
		return fail("json_rule requires detail_url")
	}
	if len(cfg.Rules) == 0 {
		return fail("json_rule requires rules")
	}
	if c.detailRules, err = newRuleSet(cfg.Rules, movieFields); err != nil {
		return fail("rules: %v", err)
	}
	if strings.TrimSpace(cfg.SearchURL) != "" {
		if c.searchRules, err = newRuleSet(cfg.SearchRules, candidateFields); err != nil {
			return fail("search_rules: %v", err)
		}
		if _, ok := c.searchRules.rules["id"]; !ok {
			return fail("search_rules must define \"id\"")
		}
		if c.resultsPath, err = parsePath(cfg.ResultsPath); err != nil {
			return fail("results_path: %v", err)
		}
	}
	if c.detailRe, c.idInQuery, err = templateRegex(cfg.DetailURL); err != nil {
		return fail("detail_url: %v", err)
	}
	return c, nil
}

func (c *compiled) checkURLTemplate(label, t string, allowed []string) error {
	if strings.TrimSpace(t) == "" {
		return nil
	}
	if err := checkTemplate(t, allowed...); err != nil {
		return fmt.Errorf("%s: %v", label, err)
	}
	sample := map[string]string{}
	for _, n := range allowed {
		sample[n] = "x"
	}
	u, err := url.Parse(renderURL(t, sample))
	if err != nil {
		return fmt.Errorf("%s: invalid URL: %v", label, err)
	}
	if err := c.al.check(u); err != nil {
		return fmt.Errorf("%s: %v", label, err)
	}
	return nil
}

// checkTemplate verifies {{...}} syntax and that only allowed placeholders are used.
func checkTemplate(t string, allowed ...string) error {
	rest := placeholderRe.ReplaceAllString(t, "")
	if strings.Contains(rest, "{{") || strings.Contains(rest, "}}") {
		return fmt.Errorf("malformed placeholder in template")
	}
	for _, m := range placeholderRe.FindAllStringSubmatch(t, -1) {
		if !slices.Contains(allowed, strings.ToLower(m[1])) {
			return fmt.Errorf("placeholder {{%s}} is not available here (allowed: %s)", m[1], strings.Join(allowed, ", "))
		}
	}
	return nil
}

func templateUses(t, name string) bool {
	for _, m := range placeholderRe.FindAllStringSubmatch(t, -1) {
		if strings.EqualFold(m[1], name) {
			return true
		}
	}
	return false
}

// renderURL expands placeholders, path-escaping before '?' and query-escaping after.
func renderURL(t string, vars map[string]string) string {
	return renderWith(t, vars, func(prefix, v string) string {
		if strings.ContainsAny(prefix, "?#") {
			return url.QueryEscape(v)
		}
		return url.PathEscape(v)
	})
}

func renderForm(t string, vars map[string]string) string {
	return renderWith(t, vars, func(_, v string) string { return url.QueryEscape(v) })
}

func renderRaw(t string, vars map[string]string) string {
	return renderWith(t, vars, func(_, v string) string { return v })
}

func renderWith(t string, vars map[string]string, esc func(prefix, v string) string) string {
	var b strings.Builder
	last := 0
	for _, m := range placeholderRe.FindAllStringSubmatchIndex(t, -1) {
		b.WriteString(t[last:m[0]])
		name := strings.ToLower(t[m[2]:m[3]])
		b.WriteString(esc(t[:m[0]], vars[name]))
		last = m[1]
	}
	b.WriteString(t[last:])
	return b.String()
}

// templateRegex builds an anchored regexp that recognises URLs produced by a template
// and captures {{id}}.
func templateRegex(t string) (re *regexp.Regexp, idInQuery bool, err error) {
	var b strings.Builder
	b.WriteString("^")
	last := 0
	seenID := false
	for _, m := range placeholderRe.FindAllStringSubmatchIndex(t, -1) {
		b.WriteString(regexp.QuoteMeta(t[last:m[0]]))
		if strings.EqualFold(t[m[2]:m[3]], "id") && !seenID {
			seenID = true
			idInQuery = strings.ContainsAny(t[:m[0]], "?#")
			b.WriteString(`([^/?#&]+)`)
		} else {
			b.WriteString(`[^/?#&]+`)
		}
		last = m[1]
	}
	b.WriteString(regexp.QuoteMeta(t[last:]))
	b.WriteString(`(?:#.*)?$`)
	if !seenID {
		return nil, false, nil
	}
	re, err = regexp.Compile(b.String())
	return re, idInQuery, err
}
