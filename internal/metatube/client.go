package metatube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

// ErrNotFound is returned when MetaTube search yields no matching movie candidates.
var ErrNotFound = errors.New("metatube: movie not found")

const (
	maxImageBytes         = 20 << 20 // 20 MiB safety cap for proxied images
	defaultFastWinGrace   = 2500 * time.Millisecond
	defaultPerProviderCap = 15 * time.Second
	defaultTranslateCap   = 8 * time.Second
	defaultMaxDetailTries = 3
)

var (
	uncensoredDateCodeRe     = regexp.MustCompile(`^\d{6}[-_]\d{2,3}$`)
	generalFallbackProviders = []string{"AVBASE", "JAV321", "JAVBUS"}
)

// ProvidersInfo represents available actor and movie providers returned by GET /v1/providers.
type ProvidersInfo struct {
	ActorProviders map[string]string `json:"actor_providers"`
	MovieProviders map[string]string `json:"movie_providers"`
}

// MovieSearchResult represents one candidate returned by GET /v1/movies/search.
type MovieSearchResult struct {
	ID          string   `json:"id"`
	Number      string   `json:"number"`
	Title       string   `json:"title"`
	Provider    string   `json:"provider"`
	Homepage    string   `json:"homepage"`
	ThumbURL    string   `json:"thumb_url"`
	CoverURL    string   `json:"cover_url"`
	Score       float64  `json:"score"`
	Actors      []string `json:"actors"`
	ReleaseDate string   `json:"release_date"`
}

// MovieInfo represents full movie metadata returned by GET /v1/movies/{provider}/{id}.
type MovieInfo struct {
	ID          string   `json:"id"`
	Number      string   `json:"number"`
	Title       string   `json:"title"`
	Summary     string   `json:"summary"`
	Provider    string   `json:"provider"`
	Homepage    string   `json:"homepage"`
	Director    string   `json:"director"`
	Actors      []string `json:"actors"`
	ThumbURL    string   `json:"thumb_url"`
	BigThumbURL string   `json:"big_thumb_url"`
	CoverURL    string   `json:"cover_url"`
	BigCoverURL string   `json:"big_cover_url"`
	Maker       string   `json:"maker"`
	Label       string   `json:"label"`
	Series      string   `json:"series"`
	Genres      []string `json:"genres"`
	Score       float64  `json:"score"`
	Runtime     int      `json:"runtime"`
	ReleaseDate string   `json:"release_date"`
}

// ScrapeResult holds the selected MovieInfo along with all ranked search candidates.
type ScrapeResult struct {
	Movie      MovieInfo           `json:"movie"`
	Candidates []MovieSearchResult `json:"candidates"`
}

type translateData struct {
	From           string `json:"from"`
	To             string `json:"to"`
	TranslatedText string `json:"translated_text"`
}

type apiErrorBody struct {
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Client communicates with a MetaTube OpenAPI v1 server.
type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client

	provMu        sync.Mutex
	providersMap  map[string]string
	providersInit bool
	fastWinGrace  time.Duration
}

// NewClient constructs a MetaTube client with the given base URL, bearer token, and timeout.
func NewClient(baseURL, token string, timeout time.Duration) *Client {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "http://metatube:8080"
	}
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	return &Client{
		baseURL:      base,
		token:        strings.TrimSpace(token),
		fastWinGrace: defaultFastWinGrace,
		httpClient: &http.Client{
			Timeout: timeout,
		},
	}
}

// NewClientFromConfig creates a MetaTube client configured from MetaTubeConfig.
func NewClientFromConfig(cfg config.MetaTubeConfig) *Client {
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	return NewClient(cfg.BaseURL, cfg.Token, timeout)
}

func (c *Client) newRequest(ctx context.Context, rawURL string, tokenOverride string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	tok := c.token
	if tok == "" {
		tok = strings.TrimSpace(tokenOverride)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	req.Header.Set("Accept", "application/json")
	return req, nil
}

func (c *Client) getJSON(ctx context.Context, rawURL string, tokenOverride string, out any) error {
	req, err := c.newRequest(ctx, rawURL, tokenOverride)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errBody apiErrorBody
		if json.Unmarshal(body, &errBody) == nil && errBody.Error != nil && errBody.Error.Message != "" {
			return fmt.Errorf("metatube HTTP %d: %s", resp.StatusCode, errBody.Error.Message)
		}
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		return fmt.Errorf("metatube HTTP %d: %s", resp.StatusCode, snippet)
	}

	envelope := struct {
		Data json.RawMessage `json:"data"`
	}{}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("metatube invalid json: %w", err)
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return fmt.Errorf("metatube empty data payload")
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("metatube decode data: %w", err)
	}
	return nil
}

// TestConnection queries GET /v1/providers to verify connectivity and inspect supported providers.
func (c *Client) TestConnection(ctx context.Context) (*ProvidersInfo, error) {
	var info ProvidersInfo
	if err := c.getJSON(ctx, c.baseURL+"/v1/providers", "", &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// SearchMovies searches for movies matching query on GET /v1/movies/search.
func (c *Client) SearchMovies(ctx context.Context, query string, provider string, fallback bool) ([]MovieSearchResult, error) {
	q := url.Values{}
	q.Set("q", strings.TrimSpace(query))
	if p := strings.TrimSpace(provider); p != "" {
		q.Set("provider", p)
	}
	if fallback {
		q.Set("fallback", "true")
	} else {
		q.Set("fallback", "false")
	}
	endpoint := c.baseURL + "/v1/movies/search?" + q.Encode()

	var results []MovieSearchResult
	req, err := c.newRequest(ctx, endpoint, "")
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errBody apiErrorBody
		if json.Unmarshal(body, &errBody) == nil && errBody.Error != nil && errBody.Error.Message != "" {
			return nil, fmt.Errorf("metatube HTTP %d: %s", resp.StatusCode, errBody.Error.Message)
		}
		return nil, fmt.Errorf("metatube HTTP %d", resp.StatusCode)
	}

	var envelope struct {
		Data []MovieSearchResult `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("metatube invalid search json: %w", err)
	}
	results = envelope.Data
	return results, nil
}

// GetMovieInfo retrieves full movie details via GET /v1/movies/{provider}/{id}.
func (c *Client) GetMovieInfo(ctx context.Context, provider, id string, lazy bool) (*MovieInfo, error) {
	p := url.PathEscape(strings.TrimSpace(provider))
	mid := url.PathEscape(strings.TrimSpace(id))
	lazyVal := "false"
	if lazy {
		lazyVal = "true"
	}
	endpoint := fmt.Sprintf("%s/v1/movies/%s/%s?lazy=%s", c.baseURL, p, mid, lazyVal)
	var info MovieInfo
	if err := c.getJSON(ctx, endpoint, "", &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// Translate translates text to the target language via GET /v1/translate.
func (c *Client) Translate(ctx context.Context, text, to string) (string, error) {
	target := strings.TrimSpace(to)
	if target == "" {
		target = "zh-CN"
	}
	q := url.Values{}
	q.Set("q", text)
	q.Set("to", target)
	endpoint := c.baseURL + "/v1/translate?" + q.Encode()

	var data translateData
	if err := c.getJSON(ctx, endpoint, "", &data); err != nil {
		return "", err
	}
	return strings.TrimSpace(data.TranslatedText), nil
}

// FetchImage proxies binary image bytes and Content-Type from GET /v1/images/{kind}/{provider}/{id}.
func (c *Client) FetchImage(ctx context.Context, kind, provider, id string) ([]byte, string, error) {
	endpoint := fmt.Sprintf("%s/v1/images/%s/%s/%s",
		c.baseURL,
		url.PathEscape(strings.TrimSpace(kind)),
		url.PathEscape(strings.TrimSpace(provider)),
		url.PathEscape(strings.TrimSpace(id)),
	)
	req, err := c.newRequest(ctx, endpoint, "")
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "image/*,*/*")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("metatube image HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxImageBytes {
		return nil, "", fmt.Errorf("metatube image exceeds max size (%d > %d bytes)", resp.ContentLength, maxImageBytes)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > maxImageBytes {
		return nil, "", fmt.Errorf("metatube image exceeds max size (%d bytes)", maxImageBytes)
	}
	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	return data, ct, nil
}

func withCfgTimeout(ctx context.Context, cfg config.MetaTubeConfig) (context.Context, context.CancelFunc) {
	if cfg.TimeoutSec > 0 {
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			return context.WithTimeout(ctx, time.Duration(cfg.TimeoutSec)*time.Second)
		}
	}
	return ctx, func() {}
}

func (c *Client) maybeTranslateTitle(ctx context.Context, info *MovieInfo, cfg config.MetaTubeConfig) {
	if !cfg.TranslateTitle || info == nil || strings.TrimSpace(info.Title) == "" {
		return
	}
	tCtx, cancel := context.WithTimeout(ctx, defaultTranslateCap)
	defer cancel()
	translated, err := c.Translate(tCtx, info.Title, cfg.TranslateTarget)
	if err == nil && translated != "" {
		info.Title = translated
	}
}

func (c *Client) getProvidersMap(ctx context.Context) map[string]string {
	c.provMu.Lock()
	if c.providersInit {
		out := make(map[string]string, len(c.providersMap))
		for k, v := range c.providersMap {
			out[k] = v
		}
		c.provMu.Unlock()
		return out
	}
	c.provMu.Unlock()

	pCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	info, err := c.TestConnection(pCtx)

	m := make(map[string]string)
	shouldCache := false
	if err == nil && info != nil {
		for k := range info.MovieProviders {
			if uk := strings.ToUpper(strings.TrimSpace(k)); uk != "" {
				m[uk] = k
			}
		}
		shouldCache = true
	} else if err != nil && strings.Contains(err.Error(), "metatube HTTP 404") {
		shouldCache = true
	}

	if shouldCache {
		c.provMu.Lock()
		c.providersMap = m
		c.providersInit = true
		c.provMu.Unlock()
	}
	return m
}

func resolveEffectiveProviders(number string, priority []string, avail map[string]string) []string {
	if len(priority) == 0 {
		priority = config.DefaultConfig().MetaTube.ProviderPriority
	}
	ordered := slices.Clone(priority)

	// Boost studio-specific providers to front when number matches dedicated formats.
	upNum := strings.ToUpper(strings.TrimSpace(number))
	var boost []string
	var skipSpecialty map[string]bool
	switch {
	case strings.HasPrefix(upNum, "FC2"):
		boost = []string{"FC2"}
	case strings.HasPrefix(upNum, "HEYZO"):
		boost = []string{"HEYZO"}
	case uncensoredDateCodeRe.MatchString(upNum):
		boost = []string{"1PONDO", "CARIBBEANCOM", "10MUSUME", "PACOPACOMAMA"}
	default:
		// Standard censored numbers never exist on FC2/HEYZO/1PONDO/CARIBBEANCOM; avoid wasted slow queries.
		skipSpecialty = map[string]bool{
			"FC2": true, "HEYZO": true, "1PONDO": true, "CARIBBEANCOM": true,
			"10MUSUME": true, "PACOPACOMAMA": true, "TOKYOHOT": true,
		}
	}

	var boosted []string
	seen := make(map[string]struct{}, len(ordered)+len(boost))
	addUpper := func(p string, allowSpecialty bool) {
		up := strings.ToUpper(strings.TrimSpace(p))
		if up == "" {
			return
		}
		if !allowSpecialty && skipSpecialty[up] {
			return
		}
		if _, exists := seen[up]; exists {
			return
		}
		seen[up] = struct{}{}
		boosted = append(boosted, up)
	}
	for _, b := range boost {
		addUpper(b, true)
	}
	for _, p := range ordered {
		addUpper(p, false)
	}
	if len(boosted) == 0 {
		for _, p := range ordered {
			addUpper(p, true)
		}
	}

	var mapped []string
	mappedSet := make(map[string]struct{}, len(boosted)+len(generalFallbackProviders))
	for _, up := range boosted {
		if len(avail) > 0 {
			if actual, ok := avail[up]; ok {
				mapped = append(mapped, actual)
				mappedSet[up] = struct{}{}
			}
		} else {
			mapped = append(mapped, up)
			mappedSet[up] = struct{}{}
		}
	}
	if len(avail) > 0 && len(boost) == 0 {
		for _, fb := range generalFallbackProviders {
			up := strings.ToUpper(strings.TrimSpace(fb))
			if up == "" {
				continue
			}
			if _, exists := mappedSet[up]; exists {
				continue
			}
			if actual, ok := avail[up]; ok {
				mapped = append(mapped, actual)
				mappedSet[up] = struct{}{}
			}
		}
	}
	if len(mapped) == 0 && len(avail) > 0 {
		// None of configured names matched server's /v1/providers list: query all-source once cleanly.
		return []string{""}
	}
	if len(mapped) == 0 {
		return []string{""}
	}
	return mapped
}

// ScrapeByNumber concurrently searches configured MetaTube providers with fast-win early stopping
// (so dead/geo-blocked providers cannot stall scraping), fetches top candidate MovieInfo,
// optionally translates the title (non-fatal on failure), and returns ranked results.
func (c *Client) ScrapeByNumber(ctx context.Context, number string, cfg config.MetaTubeConfig) (*ScrapeResult, error) {
	ctx, cancel := withCfgTimeout(ctx, cfg)
	defer cancel()

	start := time.Now()
	avail := c.getProvidersMap(ctx)
	providers := resolveEffectiveProviders(number, cfg.ProviderPriority, avail)

	perProvTimeout := defaultPerProviderCap
	if deadline, ok := ctx.Deadline(); ok {
		if rem := time.Until(deadline); rem > 0 && rem < perProvTimeout {
			perProvTimeout = rem
		}
	}

	searchCtx, searchCancel := context.WithCancel(ctx)
	defer searchCancel()

	type provResult struct {
		idx      int
		provider string
		cands    []MovieSearchResult
		err      error
	}
	ch := make(chan provResult, len(providers))

	for idx, prov := range providers {
		go func(i int, p string) {
			pCtx, pCancel := context.WithTimeout(searchCtx, perProvTimeout)
			defer pCancel()
			// Only enable server-side all-provider fallback when no explicit provider is specified;
			// otherwise N concurrent explicit-provider queries each fan out to M providers (N*M storm).
			res, err := c.SearchMovies(pCtx, number, p, p == "")
			ch <- provResult{idx: i, provider: p, cands: res, err: err}
		}(idx, prov)
	}

	completed := make([]bool, len(providers))
	doneCount := 0
	successCount := 0
	bestMatchIdx := len(providers)
	var (
		allCands   []MovieSearchResult
		errMsgs    []string
		graceTimer *time.Timer
		graceCh    <-chan time.Time
	)
	stopGrace := func() {
		if graceTimer != nil {
			graceTimer.Stop()
		}
	}
	defer stopGrace()

	allHigherFinished := func(upto int) bool {
		for k := 0; k < upto; k++ {
			if !completed[k] {
				return false
			}
		}
		return true
	}

collectLoop:
	for doneCount < len(providers) {
		select {
		case res := <-ch:
			doneCount++
			completed[res.idx] = true
			if res.err != nil {
				label := res.provider
				if label == "" {
					label = "ALL"
				}
				errMsgs = append(errMsgs, fmt.Sprintf("%s: %v", label, res.err))
			} else {
				successCount++
				if len(res.cands) > 0 {
					allCands = append(allCands, res.cands...)
					for _, cnd := range res.cands {
						if numberMatchTier(cnd.Number, number) >= 2 && res.idx < bestMatchIdx {
							bestMatchIdx = res.idx
						}
					}
				}
			}

			if bestMatchIdx < len(providers) {
				if allHigherFinished(bestMatchIdx) {
					break collectLoop
				}
				if graceTimer == nil {
					grace := c.fastWinGrace
					if grace <= 0 {
						grace = defaultFastWinGrace
					}
					graceTimer = time.NewTimer(grace)
					graceCh = graceTimer.C
				}
			}
		case <-graceCh:
			break collectLoop
		case <-ctx.Done():
			if doneCount == 0 {
				errMsgs = append(errMsgs, ctx.Err().Error())
			}
			break collectLoop
		}
	}
	searchCancel()

	// Drain any results that arrived concurrently with loop exit.
	for {
		select {
		case res := <-ch:
			if res.err == nil {
				successCount++
				allCands = append(allCands, res.cands...)
			}
		default:
			goto drained
		}
	}
drained:

	deduped := deduplicateCandidates(allCands)
	hasValidMatch := func(cands []MovieSearchResult) bool {
		for _, cnd := range cands {
			if numberMatchTier(cnd.Number, number) >= 2 {
				return true
			}
		}
		return false
	}

	// If explicit providers succeeded without finding any valid tier>=2 number match,
	// issue a single server-side fallback search (provider="", fallback=true) as a safety net.
	alreadyQueriedAll := len(providers) == 1 && providers[0] == ""
	if !alreadyQueriedAll && !hasValidMatch(deduped) && successCount > 0 && ctx.Err() == nil {
		fCtx, fCancel := context.WithTimeout(ctx, perProvTimeout)
		fbCands, fbErr := c.SearchMovies(fCtx, number, "", true)
		fCancel()
		if fbErr != nil {
			errMsgs = append(errMsgs, fmt.Sprintf("ALL: %v", fbErr))
		} else {
			successCount++
			if len(fbCands) > 0 {
				allCands = append(allCands, fbCands...)
				deduped = deduplicateCandidates(allCands)
			}
		}
	}

	if len(deduped) == 0 {
		if successCount == 0 && len(errMsgs) > 0 {
			if len(errMsgs) > 3 {
				errMsgs = append(errMsgs[:3], fmt.Sprintf("...等共 %d 源异常", len(errMsgs)))
			}
			return nil, fmt.Errorf("MetaTube 数据源全部超时或失败 (%dms): %s（若 NAS 无外网代理请为 metatube 配置 HTTP_PROXY/HTTPS_PROXY）",
				time.Since(start).Milliseconds(), strings.Join(errMsgs, "; "))
		}
		return nil, ErrNotFound
	}

	rankCandidates(deduped, number, cfg.ProviderPriority)

	validCands := make([]MovieSearchResult, 0, len(deduped))
	for _, cand := range deduped {
		if numberMatchTier(cand.Number, number) >= 2 {
			validCands = append(validCands, cand)
		}
	}
	if len(validCands) == 0 {
		return nil, ErrNotFound
	}

	var (
		info    *MovieInfo
		lastErr error
	)
	detailTries := min(defaultMaxDetailTries, len(validCands))
	for _, cand := range validCands[:detailTries] {
		dCtx, dCancel := context.WithTimeout(ctx, 12*time.Second)
		fetched, fetchErr := c.GetMovieInfo(dCtx, cand.Provider, cand.ID, true)
		dCancel()
		if fetchErr == nil && fetched != nil {
			info = fetched
			break
		}
		lastErr = fetchErr
	}
	if info == nil {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, ErrNotFound
	}

	c.maybeTranslateTitle(ctx, info, cfg)

	return &ScrapeResult{
		Movie:      *info,
		Candidates: deduped,
	}, nil
}

// ProbeLiveScrape performs a live single-movie scrape test (without translation) to verify outbound network/proxy connectivity.
func (c *Client) ProbeLiveScrape(ctx context.Context, cfg config.MetaTubeConfig, sampleNumber string) (provider string, title string, latencyMs int64, err error) {
	if strings.TrimSpace(sampleNumber) == "" {
		sampleNumber = "SSIS-001"
	}
	probeCfg := cfg
	probeCfg.TranslateTitle = false
	probeCfg.TimeoutSec = 15

	pCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	start := time.Now()
	res, err := c.ScrapeByNumber(pCtx, sampleNumber, probeCfg)
	latencyMs = time.Since(start).Milliseconds()
	if err != nil {
		return "", "", latencyMs, err
	}
	return res.Movie.Provider, res.Movie.Title, latencyMs, nil
}

func deduplicateCandidates(in []MovieSearchResult) []MovieSearchResult {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]MovieSearchResult, 0, len(in))
	for _, c := range in {
		key := strings.ToUpper(strings.TrimSpace(c.Provider)) + "::" + strings.TrimSpace(c.ID)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, c)
	}
	return out
}

// ScrapeSpecific fetches a specific provider/id movie record (used for manual candidate switching).
func (c *Client) ScrapeSpecific(ctx context.Context, provider, id string, cfg config.MetaTubeConfig) (*MovieInfo, error) {
	ctx, cancel := withCfgTimeout(ctx, cfg)
	defer cancel()

	info, err := c.GetMovieInfo(ctx, provider, id, true)
	if err != nil {
		return nil, err
	}
	c.maybeTranslateTitle(ctx, info, cfg)
	return info, nil
}

func rankCandidates(candidates []MovieSearchResult, targetNumber string, priority []string) {
	if len(priority) == 0 {
		priority = config.DefaultConfig().MetaTube.ProviderPriority
	}
	rankMap := make(map[string]int, len(priority))
	for i, p := range priority {
		if k := strings.ToUpper(strings.TrimSpace(p)); k != "" {
			if _, exists := rankMap[k]; !exists {
				rankMap[k] = i
			}
		}
	}
	defaultRank := len(priority) + 1000
	providerRank := func(provider string) int {
		if r, ok := rankMap[strings.ToUpper(strings.TrimSpace(provider))]; ok {
			return r
		}
		return defaultRank
	}

	slices.SortStableFunc(candidates, func(a, b MovieSearchResult) int {
		ta := numberMatchTier(a.Number, targetNumber)
		tb := numberMatchTier(b.Number, targetNumber)
		if ta != tb {
			if ta > tb {
				return -1
			}
			return 1
		}
		ra := providerRank(a.Provider)
		rb := providerRank(b.Provider)
		if ra != rb {
			if ra < rb {
				return -1
			}
			return 1
		}
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		return 0
	})
}

func normalizeAlnum(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToUpper(r))
		}
	}
	return b.String()
}

// canonicalAlnum also collapses FC2PPV -> FC2 and strips leading zeros between alpha prefix and digits.
func canonicalAlnum(s string) string {
	norm := normalizeAlnum(s)
	if strings.HasPrefix(norm, "FC2PPV") {
		return "FC2" + strings.TrimPrefix(norm, "FC2PPV")
	}
	i := 0
	for i < len(norm) && norm[i] >= 'A' && norm[i] <= 'Z' {
		i++
	}
	if i > 0 && i < len(norm) {
		digits := strings.TrimLeft(norm[i:], "0")
		if digits == "" {
			digits = "0"
		}
		return norm[:i] + digits
	}
	return norm
}

// SameNumber requires an exact or canonical match, as in ScrapeByNumber.
func SameNumber(candidateNumber, targetNumber string) bool {
	return numberMatchTier(candidateNumber, targetNumber) >= 2
}

func numberMatchTier(candidateNumber, targetNumber string) int {
	cTrim := strings.TrimSpace(candidateNumber)
	tTrim := strings.TrimSpace(targetNumber)
	if cTrim == "" || tTrim == "" {
		return 0
	}
	if strings.EqualFold(cTrim, tTrim) {
		return 3
	}
	cNorm := normalizeAlnum(cTrim)
	tNorm := normalizeAlnum(tTrim)
	if cNorm != "" && (cNorm == tNorm || canonicalAlnum(cTrim) == canonicalAlnum(tTrim)) {
		return 2
	}
	if cNorm != "" && tNorm != "" && (strings.Contains(cNorm, tNorm) || strings.Contains(tNorm, cNorm)) {
		return 1
	}
	return 0
}
