// Package plugins runs user-defined scraper plugins inside a sandbox and exposes each
// one as a providers.Provider (and providers.URLProvider when detail_url contains {{id}}).
//
// It deliberately depends only on the standard library plus providers and metadata.
// There is no os/exec, no reflection tricks and no embedded general purpose
// interpreter: plugins are either declarative rules (json_rule) or programs in the small
// line based DSL below, evaluated by this package's own interpreter (script_rule).
//
// # Sandbox
//
//   - Strict domain allowlist (Config.AllowedDomains): the host must equal an entry or be a
//     subdomain of it. Only http/https, no userinfo, no literal private / loopback /
//     link-local IPs, no localhost, *.local, *.internal or single-label hosts. Every hop
//     of a redirect chain is re-checked and at most 3 redirects are followed.
//     Config.AllowPrivateHosts (tests / self-hosted only) lifts the private-host ban for hosts
//     listed literally in AllowedDomains.
//   - Responses are capped (Config.MaxBytes, default 1MiB, max 8MiB), each request has a
//     timeout (Config.TimeoutSec, default 15s, max 60s) and a Search/GetMovie call has a
//     total deadline of twice that (max 60s) and at most Config.MaxRequests requests
//     (default 10, max 20).
//   - Plugins cannot touch files or the environment. Header values, cookies and API keys
//     are scrubbed from error messages and URLs in errors never include the query string.
//
// # json_rule
//
// SearchURL / DetailURL are templates; placeholders are URL-escaped:
// SearchURL: {{number}} {{canonical}} {{alias}} {{text}}; DetailURL: {{id}};
// both: {{api_key}} {{api_secret}} (from providers.Options). Without SearchURL, Search returns
// one candidate whose id is the canonical number (direct id lookup).
//
// Config.Rules maps Movie fields to rules (SearchRules does the same for candidates,
// evaluated per hit found at ResultsPath; SearchRules must contain "id"):
//
//	json:a.b[0].c        dot / bracket JSON path; `*` or [*] fans out over arrays/objects
//	regex:<re>|<group>   Go RE2 applied to the raw body (group defaults to 1, or 0)
//	const:<text>         literal
//	tpl:{{a}}-{{b}}      combines other fields of the same rule set (or query variables)
//
// Any rule may be followed by chained filters: |trim |lower |upper |date (date -> YYYY-MM-DD).
// Fields: id number title summary director actors maker label series genres tags
// release_date runtime score cover_url thumb_url poster_url extra_fanart trailer_url homepage
// (actors genres tags extra_fanart are lists; release_date is always normalised).
//
// # script_rule (DSL)
//
// One statement per line, '#' or '//' start a comment, blocks use braces:
//
//	let x = expr              define/assign a variable
//	set field = expr          replace a field (lists are flattened)
//	add field = expr          append to a field
//	if expr { ... } else if expr { ... } else { ... }
//	foreach v in expr { ... } iterates at most 200 items
//	emit                      search: finish the current candidate; detail: finish and stop
//	return                    stop the script (detail: result = fields set so far)
//
// Expressions: "string" 'string' `raw string` (no escapes), numbers, true/false, variables,
// '+' (concatenation, or addition of two numbers), == != < > <= >=, && || !, parentheses and
// function calls: fetch(url) json(body,path) jsonlist(body,path) regex(s,re[,group])
// regexall(s,re[,group]) trim lower upper replace(s,a,b) split(s,sep) join(list,sep)
// contains(s|list,x) hasprefix hassuffix default(a,b) urlescape number date(s) len first(list)
// abs_url(base,ref).
//
// Variables: mode ("search" or "detail"); in search mode number canonical alias aliases text;
// in detail mode id. Candidates may set id number title actors release_date score cover_url
// thumb_url poster_url homepage (candidates without id are dropped, max 50). Detail may set all
// Movie fields. Relative URL values are resolved against the last fetched URL.
//
// Hard limits: 10000 steps, 20 fetches (and Config.MaxRequests), 32KB script, loops of 200
// items, value size 4MiB, runtime bounded by the session deadline. Errors carry the line
// number ("script line 7: ...").
//
// Example:
//
//	if mode == "search" {
//	    let body = fetch("https://api.example.com/s?q=" + urlescape(number))
//	    foreach hit in jsonlist(body, "data.items") {
//	        set id = json(hit, "id")
//	        set title = json(hit, "title")
//	        emit
//	    }
//	} else {
//	    let body = fetch("https://api.example.com/d/" + urlescape(id))
//	    set title = json(body, "title")
//	    foreach a in jsonlist(body, "cast") {
//	        add actors = json(a, "name")
//	    }
//	    if len(json(body, "date")) > 0 {
//	        set release_date = date(json(body, "date"))
//	    }
//	    return
//	}
package plugins
