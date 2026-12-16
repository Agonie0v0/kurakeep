package tpdb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const (
	// DefaultBaseURL is the default ThePornDB API base endpoint.
	DefaultBaseURL = "https://api.theporndb.net"
	// DefaultTimeout is the default HTTP timeout for TPDB requests.
	DefaultTimeout = 30 * time.Second
	// ProviderName is the provider identifier stored on scraped MovieSearchResult and MovieInfo records.
	ProviderName = "TPDB"

	maxJSONBytes  = 8 << 20  // 8 MiB safety cap for JSON API responses
	maxImageBytes = 20 << 20 // 20 MiB safety cap for proxied TPDB images
)

// ErrUnauthorized indicates that TPDB rejected the configured API key (HTTP 401/403).
var ErrUnauthorized = errors.New("TPDB API Key 无效或已过期")

type allowedEndpointKey struct{}

type allowedLiteralEndpoint struct {
	addr netip.Addr
	port string
}

var lookupNetIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

var tpdbAPITransport = func() *http.Transport {
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		return base.Clone()
	}
	return &http.Transport{}
}()

var tpdbImageTransport = func() *http.Transport {
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.Proxy = nil
	tr.DialContext = dialSafeImageContext
	return tr
}()

func dialSafeImageContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("无效的目标地址: %w", err)
	}
	cleanHost := normalizeHost(host)
	if cleanHost == "" {
		return nil, errors.New("目标主机名为空")
	}

	allowed, hasAllowed := ctx.Value(allowedEndpointKey{}).(allowedLiteralEndpoint)
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	if literalIP, parseErr := netip.ParseAddr(cleanHost); parseErr == nil {
		unmapped := literalIP.Unmap()
		if isAlwaysBlockedIP(unmapped) {
			return nil, fmt.Errorf("禁止访问受限网络地址 (%s)", unmapped)
		}
		if isBlockedImageIP(unmapped) {
			if !(hasAllowed && allowed.addr.IsValid() && unmapped == allowed.addr && port == allowed.port) {
				return nil, fmt.Errorf("禁止访问本地或内网地址 (%s)", unmapped)
			}
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(unmapped.String(), port))
	}

	if isLocalOrPrivateHost(cleanHost) {
		return nil, fmt.Errorf("禁止访问本地或内网域名 (%s)", cleanHost)
	}

	ips, err := lookupNetIP(ctx, cleanHost)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("域名未解析出有效 IP (%s)", cleanHost)
	}
	for _, ip := range ips {
		unmapped := ip.Unmap()
		if isBlockedImageIP(unmapped) {
			return nil, fmt.Errorf("拒绝 DNS 解析至内网或本地地址 (%s -> %s)", cleanHost, unmapped)
		}
	}

	var lastErr error
	for _, ip := range ips {
		target := net.JoinHostPort(ip.Unmap().String(), port)
		conn, dialErr := dialer.DialContext(ctx, network, target)
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}

// TestResult describes the outcome of a TPDB connectivity and API key probe.
type TestResult struct {
	OK          bool   `json:"ok"`
	Message     string `json:"message"`
	SampleTitle string `json:"sample_title,omitempty"`
}

// Doer is the minimal HTTP client contract (satisfied by *http.Client and governed scraper clients).
type Doer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Client communicates with ThePornDB REST API.
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
	doer       Doer
}

// NewClient constructs a TPDB API client with default base URL and timeout fallbacks.
func NewClient(baseURL, apiKey string, timeout time.Duration) *Client {
	return NewClientWithDoer(baseURL, apiKey, timeout, nil)
}

// NewClientWithDoer constructs a TPDB API client using a custom HTTP Doer when non-nil
// (for example the scraper engine's rate-limited govDoer).
func NewClientWithDoer(baseURL, apiKey string, timeout time.Duration, doer Doer) *Client {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	hc := &http.Client{
		Timeout:   timeout,
		Transport: tpdbAPITransport,
	}
	if doer == nil {
		doer = hc
	}
	return &Client{
		baseURL:    base,
		apiKey:     strings.TrimSpace(apiKey),
		httpClient: hc,
		doer:       doer,
	}
}

// BaseURL returns the normalized base URL configured on this client.
func (c *Client) BaseURL() string {
	return c.baseURL
}

func (c *Client) sanitizeError(err error) string {
	if err == nil {
		return ""
	}
	return c.sanitizeText(err.Error())
}

func (c *Client) sanitizeText(s string) string {
	if c.apiKey != "" {
		s = strings.ReplaceAll(s, c.apiKey, "***")
	}
	return s
}

func (c *Client) newRequest(ctx context.Context, rawURL string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	req.Header.Set("Accept", "application/json")
	return req, nil
}

func (c *Client) doGet(ctx context.Context, rawURL string) (int, []byte, error) {
	req, err := c.newRequest(ctx, rawURL)
	if err != nil {
		return 0, nil, fmt.Errorf("构造 TPDB 请求失败: %s", c.sanitizeError(err))
	}
	resp, err := c.doer.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("请求 TPDB 失败: %s", c.sanitizeError(err))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBytes))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("读取 TPDB 响应失败: %s", c.sanitizeError(err))
	}
	return resp.StatusCode, body, nil
}

func (c *Client) formatHTTPError(status int, body []byte) error {
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return fmt.Errorf("%w (HTTP %d)", ErrUnauthorized, status)
	}
	if status == http.StatusTooManyRequests {
		return errors.New("TPDB 请求过于频繁，已触发限流 (HTTP 429)")
	}
	if msg := extractAPIErrorMessage(body); msg != "" {
		return fmt.Errorf("TPDB HTTP %d: %s", status, c.sanitizeText(msg))
	}
	snippet := strings.TrimSpace(c.sanitizeText(string(body)))
	if len(snippet) > 200 {
		snippet = snippet[:200]
	}
	if snippet == "" {
		return fmt.Errorf("TPDB HTTP %d", status)
	}
	return fmt.Errorf("TPDB HTTP %d: %s", status, snippet)
}

func extractAPIErrorMessage(body []byte) string {
	var parsed struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return ""
	}
	if msg := strings.TrimSpace(parsed.Message); msg != "" {
		return msg
	}
	rawErr := bytes.TrimSpace(parsed.Error)
	if len(rawErr) == 0 || bytes.Equal(rawErr, []byte("null")) {
		return ""
	}
	if rawErr[0] == '"' {
		var s string
		if json.Unmarshal(rawErr, &s) == nil {
			return strings.TrimSpace(s)
		}
		return ""
	}
	var obj struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(rawErr, &obj) == nil {
		return strings.TrimSpace(obj.Message)
	}
	return ""
}

// TestConnection probes GET /scenes?per_page=1&q=blacked to verify connectivity and API key validity.
func (c *Client) TestConnection(ctx context.Context) (*TestResult, error) {
	if strings.TrimSpace(c.apiKey) == "" {
		const msg = "TPDB API Key 不能为空"
		return &TestResult{OK: false, Message: msg}, errors.New(msg)
	}

	endpoint := c.baseURL + "/scenes?per_page=1&q=blacked"
	status, body, err := c.doGet(ctx, endpoint)
	if err != nil {
		return &TestResult{OK: false, Message: err.Error()}, err
	}
	if status < 200 || status >= 300 {
		httpErr := c.formatHTTPError(status, body)
		return &TestResult{OK: false, Message: httpErr.Error()}, httpErr
	}

	scenes, err := decodeScenesList(body)
	if err != nil {
		parseErr := fmt.Errorf("解析 TPDB 响应失败: %w", err)
		return &TestResult{OK: false, Message: parseErr.Error()}, parseErr
	}

	if len(scenes) == 0 {
		return &TestResult{
			OK:      true,
			Message: "TPDB 连接正常",
		}, nil
	}

	sample := strings.TrimSpace(scenes[0].Title)
	msg := "TPDB 连接正常"
	if sample != "" {
		msg = fmt.Sprintf("TPDB 连接正常（示例: %s）", sample)
	}
	return &TestResult{
		OK:          true,
		Message:     msg,
		SampleTitle: sample,
	}, nil
}

// SearchScenes searches TPDB scenes. When useParse is true, it queries ?parse=<query> first
// and falls back to ?q=<query> if no results are returned.
func (c *Client) SearchScenes(ctx context.Context, query string, useParse bool) ([]metadata.SearchCandidate, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}

	if useParse {
		results, err := c.searchWithParam(ctx, "parse", q)
		if err != nil {
			return nil, err
		}
		if len(results) > 0 {
			return results, nil
		}
	}

	return c.searchWithParam(ctx, "q", q)
}

func (c *Client) searchWithParam(ctx context.Context, paramKey, query string) ([]metadata.SearchCandidate, error) {
	params := url.Values{}
	params.Set(paramKey, query)
	endpoint := c.baseURL + "/scenes?" + params.Encode()

	status, body, err := c.doGet(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status < 200 || status >= 300 {
		return nil, c.formatHTTPError(status, body)
	}

	scenes, err := decodeScenesList(body)
	if err != nil {
		return nil, fmt.Errorf("TPDB 搜索响应解析失败: %w", err)
	}
	if len(scenes) == 0 {
		return nil, nil
	}

	out := make([]metadata.SearchCandidate, 0, len(scenes))
	for _, s := range scenes {
		out = append(out, s.toSearchResult())
	}
	return out, nil
}

// GetScene retrieves full metadata for a TPDB scene via GET /scenes/{id}.
func (c *Client) GetScene(ctx context.Context, id string) (*metadata.Movie, error) {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return nil, errors.New("TPDB 影片 ID 不能为空")
	}

	endpoint := fmt.Sprintf("%s/scenes/%s", c.baseURL, url.PathEscape(trimmedID))
	status, body, err := c.doGet(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, fmt.Errorf("tpdb scene %s: %w", trimmedID, metadata.ErrNotFound)
	}
	if status < 200 || status >= 300 {
		return nil, c.formatHTTPError(status, body)
	}

	scene, err := decodeSingleScene(body)
	if err != nil {
		return nil, err
	}
	if scene.resolvedID() == "" && strings.TrimSpace(scene.Title) == "" {
		return nil, fmt.Errorf("tpdb scene %s: %w", trimmedID, metadata.ErrNotFound)
	}
	info := scene.toMovieInfo(trimmedID)
	return &info, nil
}

// ScrapeFilename cleans a raw media filename, searches TPDB (with raw fallback),
// and fetches full scene details for the top match (falling back to search metadata on detail failure).
func (c *Client) ScrapeFilename(ctx context.Context, name string) (*metadata.ScrapeResult, error) {
	raw := strings.TrimSpace(name)
	if raw == "" {
		return nil, metadata.ErrNotFound
	}

	cleaned := cleanFilename(raw)

	var (
		cands []metadata.SearchCandidate
		err   error
	)
	if cleaned != "" {
		cands, err = c.SearchScenes(ctx, cleaned, true)
		if err != nil && (ctx.Err() != nil || errors.Is(err, ErrUnauthorized)) {
			return nil, err
		}
	}
	if len(cands) == 0 && raw != cleaned {
		rawCands, rawErr := c.SearchScenes(ctx, raw, true)
		if rawErr != nil {
			return nil, rawErr
		}
		cands = rawCands
		err = nil
	}
	if err != nil {
		return nil, err
	}
	if len(cands) == 0 {
		return nil, metadata.ErrNotFound
	}

	queryText := cleaned
	if queryText == "" {
		queryText = raw
	}
	ranked := rankTPDBCandidates(queryText, cands)
	top := ranked[0]
	topRel := top.Confidence

	conflict := false
	conflictReason := ""
	if topRel < tpdbStrongRelevance {
		conflict = true
		conflictReason = fmt.Sprintf("TPDB match %q has weak or conflicting relevance (%.2f) for %q", top.Title, topRel, queryText)
	} else {
		ambiguous := 0
		for _, other := range ranked[1:] {
			if top.ID != "" && other.ID != "" && top.ID == other.ID {
				continue
			}
			if !isDecisiveTPDBWinner(topRel, other.Confidence) {
				ambiguous++
			}
		}
		if ambiguous > 0 {
			conflict = true
			conflictReason = fmt.Sprintf("TPDB returned %d plausible works for %q", ambiguous+1, queryText)
		}
	}

	if conflict {
		movie := movieInfoFromSearchResult(top)
		movie.Warnings = append(movie.Warnings, conflictReason)
		return &metadata.ScrapeResult{
			Movie:          movie,
			Candidates:     ranked,
			Warnings:       []string{conflictReason},
			Conflict:       true,
			ConflictReason: conflictReason,
		}, nil
	}

	var movie metadata.Movie
	if strings.TrimSpace(top.ID) != "" {
		info, detailErr := c.GetScene(ctx, top.ID)
		if detailErr == nil && info != nil {
			movie = *info
			fillMovieDefaults(&movie, top)
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		} else {
			movie = movieInfoFromSearchResult(top)
		}
	} else {
		movie = movieInfoFromSearchResult(top)
	}

	return &metadata.ScrapeResult{
		Movie:      movie,
		Candidates: ranked,
	}, nil
}

const (
	tpdbMinRelevance    = 0.25
	tpdbStrongRelevance = 0.75
)

func rankTPDBCandidates(queryText string, in []metadata.SearchCandidate) []metadata.SearchCandidate {
	out := make([]metadata.SearchCandidate, len(in))
	for i, c := range in {
		c.Confidence = tpdbFreeTextRelevance(queryText, c)
		out[i] = c
	}
	sort.Slice(out, func(i, j int) bool {
		if math.Abs(out[i].Confidence-out[j].Confidence) > 1e-9 {
			return out[i].Confidence > out[j].Confidence
		}
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		ti, tj := strings.ToLower(strings.TrimSpace(out[i].Title)), strings.ToLower(strings.TrimSpace(out[j].Title))
		if ti != tj {
			return ti < tj
		}
		if out[i].ReleaseDate != out[j].ReleaseDate {
			return out[i].ReleaseDate > out[j].ReleaseDate
		}
		if out[i].Number != out[j].Number {
			return out[i].Number < out[j].Number
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func isDecisiveTPDBWinner(topRel, otherRel float64) bool {
	if topRel >= 0.98 && otherRel < 0.95 {
		return true
	}
	return topRel >= tpdbStrongRelevance && (topRel-otherRel) >= 0.20
}

func tpdbNormFreeText(s string) string {
	s = norm.NFKC.String(s)
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func tpdbUniqueTokens(normStr string) []string {
	if normStr == "" {
		return nil
	}
	fields := strings.Fields(normStr)
	out := make([]string, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if _, ok := seen[f]; !ok {
			seen[f] = struct{}{}
			out = append(out, f)
		}
	}
	return out
}

func tpdbTokenOverlapStats(queryToks, candToks []string) (cov, jaccard float64, overlap int) {
	if len(queryToks) == 0 || len(candToks) == 0 {
		return 0, 0, 0
	}
	set := make(map[string]struct{}, len(candToks))
	for _, t := range candToks {
		set[t] = struct{}{}
	}
	for _, t := range queryToks {
		if _, ok := set[t]; ok {
			overlap++
		}
	}
	if overlap == 0 {
		return 0, 0, 0
	}
	cov = float64(overlap) / float64(len(queryToks))
	union := len(queryToks) + len(candToks) - overlap
	if union > 0 {
		jaccard = float64(overlap) / float64(union)
	}
	return cov, jaccard, overlap
}

func tpdbContainsTokenPhrase(haystack, needle string) bool {
	if haystack == "" || needle == "" {
		return false
	}
	if haystack == needle {
		return true
	}
	return strings.Contains(" "+haystack+" ", " "+needle+" ")
}

func tpdbBigramSimilarity(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 || len(rb) == 0 {
		return 0
	}
	if string(ra) == string(rb) {
		return 1
	}
	bigrams := func(r []rune) map[string]int {
		m := map[string]int{}
		if len(r) == 1 {
			m[string(r)]++
			return m
		}
		for i := 0; i+1 < len(r); i++ {
			m[string(r[i:i+2])]++
		}
		return m
	}
	ma, mb := bigrams(ra), bigrams(rb)
	inter, total := 0, 0
	for k, va := range ma {
		total += va
		if vb, ok := mb[k]; ok {
			inter += min(va, vb)
		}
	}
	for _, vb := range mb {
		total += vb
	}
	if total == 0 {
		return 0
	}
	return 2 * float64(inter) / float64(total)
}

type tpdbNumericID struct {
	label string
	num   string
}

var tpdbCJKPartRe = regexp.MustCompile(`第\s*0*(\d+)\s*[部集话話卷巻回期篇]`)
var tpdbDateTripleRe = regexp.MustCompile(`(?:^|[^\p{L}\p{N}])(?:19|20)?(\d{2})[-./\s]+(\d{1,2})[-./\s]+(\d{1,2})(?:$|[^\p{L}\p{N}])`)

func tpdbCanonPartLabel(s string) string {
	switch s {
	case "part", "pt":
		return "part"
	case "vol", "volume":
		return "vol"
	case "ep", "episode":
		return "ep"
	default:
		return ""
	}
}

func tpdbTrimZeros(s string) string {
	out := strings.TrimLeft(s, "0")
	if out == "" {
		return "0"
	}
	return out
}

func tpdbIsDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func tpdbExtractNumericIDs(raw string) []tpdbNumericID {
	s := norm.NFKC.String(strings.ToLower(raw))
	var toks []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			toks = append(toks, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case r == '#':
			flush()
			toks = append(toks, "#")
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			cur.WriteRune(r)
		default:
			flush()
		}
	}
	flush()

	var ids []tpdbNumericID
	for i := 0; i < len(toks); i++ {
		tok := toks[i]
		if tok == "#" {
			if i+1 < len(toks) && tpdbIsDigits(toks[i+1]) {
				ids = append(ids, tpdbNumericID{label: "#", num: tpdbTrimZeros(toks[i+1])})
				i++
			}
			continue
		}
		if tpdbIsDigits(tok) {
			lbl := ""
			if i > 0 {
				lbl = tpdbCanonPartLabel(toks[i-1])
			}
			ids = append(ids, tpdbNumericID{label: lbl, num: tpdbTrimZeros(tok)})
			continue
		}
		// Handle attached forms like "part1", "vol2", "ep10", "pt3".
		splitIdx := -1
		for k := 0; k < len(tok); k++ {
			if tok[k] >= '0' && tok[k] <= '9' {
				splitIdx = k
				break
			}
			if tok[k] < 'a' || tok[k] > 'z' {
				splitIdx = -1
				break
			}
		}
		if splitIdx > 0 && tpdbIsDigits(tok[splitIdx:]) {
			if lbl := tpdbCanonPartLabel(tok[:splitIdx]); lbl != "" {
				ids = append(ids, tpdbNumericID{label: lbl, num: tpdbTrimZeros(tok[splitIdx:])})
			}
		}
	}
	for _, m := range tpdbCJKPartRe.FindAllStringSubmatch(s, -1) {
		ids = append(ids, tpdbNumericID{label: "part", num: tpdbTrimZeros(m[1])})
	}
	return ids
}

func tpdbNumericSetsEqual(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func tpdbNumericIdentifiersConflict(queryText string, cand metadata.SearchCandidate) bool {
	qIDs := tpdbExtractNumericIDs(queryText)
	tIDs := tpdbExtractNumericIDs(cand.Title)
	if len(qIDs) == 0 || len(tIDs) == 0 {
		return false
	}
	qLabeled := map[string]struct{}{}
	tLabeled := map[string]struct{}{}
	qAll := map[string]struct{}{}
	tAll := map[string]struct{}{}
	for _, id := range qIDs {
		qAll[id.num] = struct{}{}
		if id.label != "" {
			qLabeled[id.num] = struct{}{}
		}
	}
	hasFourDigitTitle := false
	for _, id := range tIDs {
		tAll[id.num] = struct{}{}
		if len(id.num) == 4 {
			hasFourDigitTitle = true
		}
		if id.label != "" {
			tLabeled[id.num] = struct{}{}
		}
	}
	if len(qLabeled) > 0 && len(tLabeled) > 0 {
		if !tpdbNumericSetsEqual(qLabeled, tLabeled) {
			return true
		}
		for n := range tAll {
			if _, ok := qAll[n]; !ok {
				return true
			}
		}
		return false
	}
	// If query contains a date triple (e.g. 24 03 15 or 2024 03 15) and title does not use a 4-digit year,
	// avoid falsely colliding the date tokens against a trailing part number when other numbers exist.
	if !hasFourDigitTitle {
		qn := tpdbNormFreeText(queryText)
		if m := tpdbDateTripleRe.FindStringSubmatch(qn); m != nil {
			mo, _ := strconv.Atoi(m[2])
			da, _ := strconv.Atoi(m[3])
			if mo >= 1 && mo <= 12 && da >= 1 && da <= 31 {
				dateParts := map[string]struct{}{
					tpdbTrimZeros(m[1]): {},
					tpdbTrimZeros(m[2]): {},
					tpdbTrimZeros(m[3]): {},
				}
				if len(m[1]) == 4 {
					dateParts[tpdbTrimZeros(m[1][2:])] = struct{}{}
				}
				filtered := map[string]struct{}{}
				for _, id := range qIDs {
					if id.label != "" {
						filtered[id.num] = struct{}{}
						continue
					}
					if _, isDate := dateParts[id.num]; !isDate {
						filtered[id.num] = struct{}{}
					}
				}
				if len(filtered) > 0 {
					qAll = filtered
				}
			}
		}
	}
	return !tpdbNumericSetsEqual(qAll, tAll)
}

func tpdbHasExplicitPartMarker(raw string) bool {
	for _, id := range tpdbExtractNumericIDs(raw) {
		if id.label != "" {
			return true
		}
	}
	return false
}

func tpdbFreeTextRelevance(queryText string, cand metadata.SearchCandidate) float64 {
	if strings.TrimSpace(queryText) == "" {
		return 1.0
	}
	nq := tpdbNormFreeText(queryText)
	if nq == "" {
		return 1.0
	}
	nt := tpdbNormFreeText(cand.Title)
	nn := tpdbNormFreeText(cand.Number)
	if nt == "" && nn == "" {
		return 0
	}
	numConflict := tpdbNumericIdentifiersConflict(queryText, cand)
	if nt == nq && !numConflict {
		return 1.0
	}
	if !numConflict && nn != "" && metadata.NormalizeAlnum(queryText) == metadata.NormalizeAlnum(cand.Number) {
		return 0.95
	}

	qToks := tpdbUniqueTokens(nq)
	tToks := tpdbUniqueTokens(nt)
	tCov, tJac, _ := tpdbTokenOverlapStats(qToks, tToks)
	compactQ := strings.ReplaceAll(nq, " ", "")
	compactT := strings.ReplaceAll(nt, " ", "")
	titleSim := tpdbBigramSimilarity(compactQ, compactT)

	score := 0.0
	switch {
	case nt != "" && tpdbContainsTokenPhrase(nt, nq):
		ratio := float64(len([]rune(nq))) / float64(max(1, len([]rune(nt))))
		score = 0.70 + 0.25*ratio
	case nt != "" && len([]rune(nt)) >= 3 && tpdbContainsTokenPhrase(nq, nt):
		score = 0.45 + 0.40*tCov
	default:
		score = 0.55*tCov + 0.30*tJac
		if len(qToks) <= 1 && len(tToks) <= 1 && titleSim > score {
			score = titleSim
		}
	}

	combined := tpdbNormFreeText(cand.Title + " " + cand.Number + " " + strings.Join(cand.Actors, " "))
	cToks := tpdbUniqueTokens(combined)
	cCov, cJac, cOverlap := tpdbTokenOverlapStats(qToks, cToks)
	if cOverlap == 0 && titleSim < 0.35 {
		return 0
	}
	if combScore := 0.50*cCov + 0.25*cJac; combScore > score {
		if combScore > 0.78 {
			combScore = 0.78
		}
		score = combScore
	}
	if numConflict {
		if score > 0.45 {
			score = 0.45
		} else if score >= tpdbMinRelevance {
			score = max(tpdbMinRelevance, score*0.75)
		}
	} else if tpdbHasExplicitPartMarker(queryText) && len(tpdbExtractNumericIDs(cand.Title)) == 0 &&
		(nn == "" || metadata.NormalizeAlnum(queryText) != metadata.NormalizeAlnum(cand.Number)) {
		if score > 0.65 {
			score = 0.65
		}
	}
	if score > 1.0 {
		score = 1.0
	}
	return score
}

// FetchImage downloads an allowed TPDB cover/poster image after SSRF whitelist and DNS-rebinding IP validation.
func (c *Client) FetchImage(ctx context.Context, rawURL string) ([]byte, string, error) {
	if !IsAllowedImageURL(rawURL, c.baseURL) {
		return nil, "", errors.New("不允许访问的图片域名或协议")
	}

	reqCtx := ctx
	if allowed, ok := parseConfiguredLiteralEndpoint(c.baseURL); ok {
		reqCtx = context.WithValue(ctx, allowedEndpointKey{}, allowed)
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimSpace(rawURL), nil)
	if err != nil {
		return nil, "", fmt.Errorf("构造图片请求失败: %s", c.sanitizeError(err))
	}
	req.Header.Set("Accept", "image/*,*/*")
	if u, uErr := url.Parse(rawURL); uErr == nil {
		if cfgU, cfgErr := url.Parse(c.baseURL); cfgErr == nil && c.apiKey != "" && strings.EqualFold(u.Host, cfgU.Host) {
			req.Header.Set("Authorization", "Bearer "+c.apiKey)
		}
	}

	imgClient := &http.Client{
		Timeout:   c.httpClient.Timeout,
		Transport: tpdbImageTransport,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("图片重定向次数过多")
			}
			if !IsAllowedImageURL(r.URL.String(), c.baseURL) {
				return errors.New("禁止重定向到非白名单图片地址")
			}
			return nil
		},
	}

	resp, err := imgClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("拉取 TPDB 图片失败: %s", c.sanitizeError(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("TPDB 图片 HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxImageBytes {
		return nil, "", fmt.Errorf("TPDB 图片体积超过上限 (%d bytes)", maxImageBytes)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("读取 TPDB 图片失败: %w", err)
	}
	if int64(len(data)) > maxImageBytes {
		return nil, "", fmt.Errorf("TPDB 图片体积超过上限 (%d bytes)", maxImageBytes)
	}
	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	return data, ct, nil
}

func parseConfiguredLiteralEndpoint(configuredBaseURL string) (allowedLiteralEndpoint, bool) {
	cfgBase := strings.TrimSpace(configuredBaseURL)
	if cfgBase == "" {
		return allowedLiteralEndpoint{}, false
	}
	u, err := url.Parse(cfgBase)
	if err != nil || u.Opaque != "" || u.User != nil {
		return allowedLiteralEndpoint{}, false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return allowedLiteralEndpoint{}, false
	}
	host := normalizeHost(u.Hostname())
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return allowedLiteralEndpoint{}, false
	}
	unmapped := addr.Unmap()
	if isAlwaysBlockedIP(unmapped) {
		return allowedLiteralEndpoint{}, false
	}
	return allowedLiteralEndpoint{
		addr: unmapped,
		port: effectivePort(u, scheme),
	}, true
}

// IsAllowedImageURL checks rawURL against an SSRF allowlist.
// Only https is allowed (except http when matching configuredBaseURL's host and scheme),
// and the host must match theporndb.net, *.theporndb.net, metadataapi.net, *.metadataapi.net,
// or configuredBaseURL's host, rejecting loopback/private addresses and arbitrary external domains.
func IsAllowedImageURL(rawURL, configuredBaseURL string) bool {
	raw := strings.TrimSpace(rawURL)
	if raw == "" || strings.ContainsAny(raw, "\\\r\n\t\x00") {
		return false
	}

	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil {
		return false
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return false
	}

	host := normalizeHost(u.Hostname())
	if host == "" {
		return false
	}
	if addr, addrErr := netip.ParseAddr(host); addrErr == nil && isAlwaysBlockedIP(addr) {
		return false
	}

	cfgBase := strings.TrimSpace(configuredBaseURL)
	var cfgU *url.URL
	var cfgHost, cfgScheme string
	if cfgBase != "" {
		if parsedCfg, cfgErr := url.Parse(cfgBase); cfgErr == nil && parsedCfg.Opaque == "" && parsedCfg.User == nil {
			s := strings.ToLower(parsedCfg.Scheme)
			h := normalizeHost(parsedCfg.Hostname())
			if (s == "http" || s == "https") && h != "" {
				cfgU = parsedCfg
				cfgScheme = s
				cfgHost = h
			}
		}
	}

	matchesConfiguredHost := cfgU != nil && host == cfgHost

	if scheme == "http" {
		if !matchesConfiguredHost || cfgScheme != "http" {
			return false
		}
		if effectivePort(u, scheme) != effectivePort(cfgU, cfgScheme) {
			return false
		}
		return true
	}

	// scheme == "https"
	if matchesConfiguredHost {
		if isLocalOrPrivateHost(host) {
			return effectivePort(u, scheme) == effectivePort(cfgU, cfgScheme)
		}
		port := u.Port()
		return port == "" || port == "443" || effectivePort(u, scheme) == effectivePort(cfgU, cfgScheme)
	}

	if isLocalOrPrivateHost(host) {
		return false
	}

	port := u.Port()
	if port != "" && port != "443" {
		return false
	}

	return matchesAllowedTPDBDomain(host)
}

func normalizeHost(h string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
}

func effectivePort(u *url.URL, scheme string) string {
	if p := u.Port(); p != "" {
		return p
	}
	if scheme == "http" {
		return "80"
	}
	return "443"
}

func matchesAllowedTPDBDomain(host string) bool {
	return host == "theporndb.net" ||
		strings.HasSuffix(host, ".theporndb.net") ||
		host == "metadataapi.net" ||
		strings.HasSuffix(host, ".metadataapi.net")
}

func isAlwaysBlockedIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	unmapped := addr.Unmap()
	return unmapped.IsLinkLocalUnicast() ||
		unmapped.IsLinkLocalMulticast() ||
		unmapped.IsMulticast() ||
		unmapped.IsUnspecified()
}

func isBlockedImageIP(addr netip.Addr) bool {
	if isAlwaysBlockedIP(addr) {
		return true
	}
	unmapped := addr.Unmap()
	return unmapped.IsLoopback() || unmapped.IsPrivate()
}

func isLocalOrPrivateHost(host string) bool {
	if host == "" ||
		host == "localhost" ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") ||
		strings.HasSuffix(host, ".localdomain") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return isBlockedImageIP(addr)
}

// --- JSON models & decoding helpers ---

type flexStringID string

func (f *flexStringID) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*f = flexStringID(strings.TrimSpace(s))
		return nil
	}
	var num json.Number
	if err := json.Unmarshal(trimmed, &num); err != nil {
		return err
	}
	*f = flexStringID(strings.TrimSpace(num.String()))
	return nil
}

func (f flexStringID) String() string {
	return string(f)
}

type flexFloat struct {
	val float64
	ok  bool
}

func (f *flexFloat) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = flexFloat{}
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*f = flexFloat{}
			return nil
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			*f = flexFloat{}
			return nil
		}
		*f = flexFloat{val: v, ok: true}
		return nil
	}
	var v float64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return err
	}
	*f = flexFloat{val: v, ok: true}
	return nil
}

type tpdbImageSet struct {
	Full   string `json:"full"`
	Large  string `json:"large"`
	Medium string `json:"medium"`
	Small  string `json:"small"`
	Raw    string `json:"-"`
}

func (img *tpdbImageSet) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("[]")) {
		*img = tpdbImageSet{}
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		img.Raw = strings.TrimSpace(s)
		return nil
	}
	type alias tpdbImageSet
	var a alias
	if err := json.Unmarshal(trimmed, &a); err != nil {
		return err
	}
	*img = tpdbImageSet(a)
	return nil
}

func (img tpdbImageSet) bestLarge() string {
	return firstNonEmpty(img.Large, img.Full, img.Raw, img.Medium, img.Small)
}

func (img tpdbImageSet) bestFull() string {
	return firstNonEmpty(img.Full, img.Large, img.Raw, img.Medium, img.Small)
}

func (img tpdbImageSet) bestThumb() string {
	return firstNonEmpty(img.Medium, img.Small, img.Large, img.Full, img.Raw)
}

type tpdbSite struct {
	ID        flexStringID `json:"id"`
	Name      string       `json:"name"`
	ShortName string       `json:"short_name"`
}

func (s *tpdbSite) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("[]")) {
		*s = tpdbSite{}
		return nil
	}
	type alias tpdbSite
	var a alias
	if err := json.Unmarshal(trimmed, &a); err != nil {
		return err
	}
	*s = tpdbSite(a)
	return nil
}

type tpdbNamedItem struct {
	Name   string `json:"name"`
	Parent *struct {
		Name string `json:"name"`
	} `json:"parent"`
}

func (n *tpdbNamedItem) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*n = tpdbNamedItem{}
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		n.Name = strings.TrimSpace(s)
		return nil
	}
	type alias tpdbNamedItem
	var a alias
	if err := json.Unmarshal(trimmed, &a); err != nil {
		return err
	}
	*n = tpdbNamedItem(a)
	return nil
}

func (n tpdbNamedItem) resolvedName() string {
	if s := strings.TrimSpace(n.Name); s != "" {
		return s
	}
	if n.Parent != nil {
		return strings.TrimSpace(n.Parent.Name)
	}
	return ""
}

type tpdbScene struct {
	ID          flexStringID    `json:"id"`
	LegacyID    flexStringID    `json:"_id"`
	Title       string          `json:"title"`
	Slug        string          `json:"slug"`
	Description string          `json:"description"`
	Date        string          `json:"date"`
	Duration    flexFloat       `json:"duration"`
	Rating      flexFloat       `json:"rating"`
	URL         string          `json:"url"`
	Image       string          `json:"image"`
	Poster      string          `json:"poster"`
	Posters     tpdbImageSet    `json:"posters"`
	Background  tpdbImageSet    `json:"background"`
	Site        *tpdbSite       `json:"site"`
	Performers  []tpdbNamedItem `json:"performers"`
	Tags        []tpdbNamedItem `json:"tags"`
	Directors   []tpdbNamedItem `json:"directors"`
}

func decodeScenesList(body []byte) ([]tpdbScene, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errors.New("empty response body")
	}
	if trimmed[0] == '[' {
		var list []tpdbScene
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, err
		}
		return list, nil
	}

	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return nil, err
	}
	data := bytes.TrimSpace(envelope.Data)
	if len(data) == 0 {
		return nil, errors.New("missing data field in TPDB response")
	}
	if bytes.Equal(data, []byte("null")) {
		return nil, nil
	}
	var list []tpdbScene
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func decodeSingleScene(body []byte) (tpdbScene, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return tpdbScene{}, errors.New("TPDB 响应内容为空")
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &rawMap); err != nil {
		return tpdbScene{}, fmt.Errorf("TPDB 详情 JSON 解析失败: %w", err)
	}
	if dataRaw, hasData := rawMap["data"]; hasData {
		dataTrimmed := bytes.TrimSpace(dataRaw)
		if bytes.Equal(dataTrimmed, []byte("null")) {
			return tpdbScene{}, metadata.ErrNotFound
		}
		if len(dataTrimmed) > 0 {
			var scene tpdbScene
			if err := json.Unmarshal(dataTrimmed, &scene); err != nil {
				return tpdbScene{}, fmt.Errorf("TPDB 详情字段解析失败: %w", err)
			}
			return scene, nil
		}
	}

	var scene tpdbScene
	if err := json.Unmarshal(trimmed, &scene); err != nil {
		return tpdbScene{}, fmt.Errorf("TPDB 详情字段解析失败: %w", err)
	}
	return scene, nil
}

func (s tpdbScene) resolvedID() string {
	return firstNonEmpty(s.ID.String(), s.LegacyID.String())
}

func (s tpdbScene) resolvedSiteName() string {
	if s.Site == nil {
		return ""
	}
	return firstNonEmpty(s.Site.Name, s.Site.ShortName)
}

func (s tpdbScene) resolvedActors() []string {
	return collectUniqueNames(s.Performers)
}

func (s tpdbScene) resolvedGenres() []string {
	return collectUniqueNames(s.Tags)
}

func (s tpdbScene) resolvedDirector() string {
	dirs := collectUniqueNames(s.Directors)
	return strings.Join(dirs, ", ")
}

func (s tpdbScene) resolvedImages() (cover, bigCover, thumb, bigThumb string) {
	cover = firstNonEmpty(s.Posters.bestLarge(), s.Poster, s.Image, s.Background.bestLarge())
	bigCover = firstNonEmpty(s.Posters.bestFull(), s.Background.bestFull(), cover)
	thumb = firstNonEmpty(s.Posters.bestThumb(), s.Image, s.Background.bestThumb(), cover)
	bigThumb = firstNonEmpty(s.Background.bestLarge(), s.Posters.bestLarge(), thumb)
	return cover, bigCover, thumb, bigThumb
}

func (s tpdbScene) resolvedNumber(fallbackID string) string {
	if slug := strings.TrimSpace(s.Slug); slug != "" {
		return slug
	}
	site := s.resolvedSiteName()
	date := strings.TrimSpace(s.Date)
	if site != "" && date != "" {
		return site + "-" + date
	}
	return firstNonEmpty(s.resolvedID(), fallbackID)
}

func (s tpdbScene) resolvedRuntimeMinutes() int {
	if !s.Duration.ok || s.Duration.val <= 0 {
		return 0
	}
	// TPDB reports scene duration in seconds, whereas MovieInfo.Runtime is in minutes.
	mins := int(math.Round(s.Duration.val / 60.0))
	if mins == 0 {
		return 1
	}
	return mins
}

func (s tpdbScene) toSearchResult() metadata.SearchCandidate {
	id := s.resolvedID()
	cover, _, thumb, _ := s.resolvedImages()
	var score float64
	if s.Rating.ok {
		score = s.Rating.val
	}
	return metadata.SearchCandidate{
		ID:          id,
		Number:      s.resolvedNumber(id),
		Title:       strings.TrimSpace(s.Title),
		Provider:    ProviderName,
		Homepage:    strings.TrimSpace(s.URL),
		ThumbURL:    thumb,
		CoverURL:    cover,
		Score:       score,
		Actors:      s.resolvedActors(),
		ReleaseDate: strings.TrimSpace(s.Date),
	}
}

func (s tpdbScene) toMovieInfo(requestedID string) metadata.Movie {
	id := firstNonEmpty(s.resolvedID(), requestedID)
	siteName := s.resolvedSiteName()
	cover, bigCover, thumb, bigThumb := s.resolvedImages()
	var score float64
	if s.Rating.ok {
		score = s.Rating.val
	}
	return metadata.Movie{
		ID:          id,
		Number:      s.resolvedNumber(id),
		Title:       strings.TrimSpace(s.Title),
		Summary:     strings.TrimSpace(s.Description),
		Provider:    ProviderName,
		Homepage:    strings.TrimSpace(s.URL),
		Director:    s.resolvedDirector(),
		Actors:      s.resolvedActors(),
		ThumbURL:    thumb,
		BigThumbURL: bigThumb,
		CoverURL:    cover,
		BigCoverURL: bigCover,
		Maker:       siteName,
		Label:       siteName,
		Genres:      s.resolvedGenres(),
		Score:       score,
		Runtime:     s.resolvedRuntimeMinutes(),
		ReleaseDate: strings.TrimSpace(s.Date),
	}
}

func movieInfoFromSearchResult(r metadata.SearchCandidate) metadata.Movie {
	provider := strings.TrimSpace(r.Provider)
	if provider == "" {
		provider = ProviderName
	}
	actors := slices.Clone(r.Actors)
	if actors == nil {
		actors = []string{}
	}
	cover := firstNonEmpty(r.CoverURL, r.ThumbURL)
	thumb := firstNonEmpty(r.ThumbURL, r.CoverURL)
	return metadata.Movie{
		ID:          strings.TrimSpace(r.ID),
		Number:      strings.TrimSpace(r.Number),
		Title:       strings.TrimSpace(r.Title),
		Provider:    provider,
		Homepage:    strings.TrimSpace(r.Homepage),
		Actors:      actors,
		ThumbURL:    thumb,
		CoverURL:    cover,
		Genres:      []string{},
		Score:       r.Score,
		ReleaseDate: strings.TrimSpace(r.ReleaseDate),
	}
}

func fillMovieDefaults(m *metadata.Movie, fallback metadata.SearchCandidate) {
	if m.Provider == "" {
		m.Provider = ProviderName
	}
	if m.ID == "" {
		m.ID = strings.TrimSpace(fallback.ID)
	}
	if m.Number == "" {
		m.Number = strings.TrimSpace(fallback.Number)
	}
	if m.Title == "" {
		m.Title = strings.TrimSpace(fallback.Title)
	}
	if len(m.Actors) == 0 && len(fallback.Actors) > 0 {
		m.Actors = slices.Clone(fallback.Actors)
	}
	if m.ReleaseDate == "" {
		m.ReleaseDate = strings.TrimSpace(fallback.ReleaseDate)
	}
	if m.CoverURL == "" {
		m.CoverURL = firstNonEmpty(fallback.CoverURL, fallback.ThumbURL)
	}
	if m.ThumbURL == "" {
		m.ThumbURL = firstNonEmpty(fallback.ThumbURL, fallback.CoverURL)
	}
}

func collectUniqueNames(items []tpdbNamedItem) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, it := range items {
		name := it.resolvedName()
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, name)
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// --- Filename cleaning ---

var knownStripExts = map[string]struct{}{
	".mp4": {}, ".mkv": {}, ".avi": {}, ".mov": {}, ".wmv": {},
	".ts": {}, ".m2ts": {}, ".flv": {}, ".webm": {}, ".rmvb": {},
	".mpg": {}, ".mpeg": {}, ".m4v": {}, ".3gp": {}, ".iso": {},
	".srt": {}, ".ass": {}, ".ssa": {}, ".vtt": {}, ".nfo": {},
}

const cleanSep = `[\s._\-\[\]()【】（）{}「」『』@,/\\|+~～!！?？]`

var (
	fnURLRe        = regexp.MustCompile(`(?i)https?://[^\s\]\)】）}]+`)
	fnDomainAtRe   = regexp.MustCompile(`(?i)(?:^|` + cleanSep + `)(?:https?://)?(?:www\.)?[a-z0-9][a-z0-9.\-]{0,40}\.[a-z]{2,10}\s*@`)
	fnBracketURLRe = regexp.MustCompile(`(?i)[\[\(【（][^\]\)】）]*(?:https?://|www\.|\.(?:com|net|org|cc|tv|la|io|xyz|vip|top|info|club|site|one|app|live|biz|pro|to|ws|pw|gg|fm|si|me|im|su|fun|icu|shop|work|link|online|space|moe))[^\]\)】）]*[\]\)】）]`)
	fnWWWDomainRe  = regexp.MustCompile(`(?i)(?:^|` + cleanSep + `)www\.[a-z0-9][a-z0-9\-]*(?:\.[a-z0-9\-]+)+(?:/[^\s\]\)】）}]*)?(?:$|` + cleanSep + `)`)
	fnTechTokenRe  = regexp.MustCompile(`(?i)(^|` + cleanSep + `)(?:480[pi]|720[pi]|1080[pi]|2160[pi]|4320[pi]|2k|4k|8k|60fps|30fps|120fps|[xh]\.?26[45]|hevc|avc|aac|ac3|dts|flac|fhd|uhd|hdr10?|dvdrip|bdrip|webrip|web-?dl|bluray|hdtv|hdrip|10bit|8bit|remux|mp4|mkv|avi|mov|wmv|flv|\d{3,4}x\d{3,4})($|` + cleanSep + `)`)
	fnEmptyBrackRe = regexp.MustCompile(`\[\s*\]|\(\s*\)|【\s*】|（\s*）`)
	fnAnyBracketRe = regexp.MustCompile(`[\[\]()【】（）]`)
	fnMultiSpaceRe = regexp.MustCompile(`\s+`)
)

func stripKnownExt(name string) string {
	trimmed := strings.TrimSpace(name)
	if idx := strings.LastIndex(trimmed, "."); idx > 0 {
		ext := strings.ToLower(trimmed[idx:])
		if _, ok := knownStripExts[ext]; ok {
			return trimmed[:idx]
		}
	}
	return trimmed
}

func cleanFilename(raw string) string {
	s := stripKnownExt(raw)
	s = fnURLRe.ReplaceAllString(s, " ")
	s = fnBracketURLRe.ReplaceAllString(s, " ")
	s = fnDomainAtRe.ReplaceAllString(s, " ")
	s = fnWWWDomainRe.ReplaceAllString(s, " ")

	for range 8 {
		next := fnTechTokenRe.ReplaceAllString(s, "$1 $2")
		if next == s {
			break
		}
		s = next
	}

	s = fnEmptyBrackRe.ReplaceAllString(s, " ")
	s = fnAnyBracketRe.ReplaceAllString(s, " ")
	s = strings.NewReplacer(".", " ", "_", " ").Replace(s)
	s = fnMultiSpaceRe.ReplaceAllString(s, " ")
	return strings.Trim(strings.TrimSpace(s), "- ")
}
