package metatube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

// ErrNotFound is returned when MetaTube search yields no matching movie candidates.
var ErrNotFound = errors.New("metatube: movie not found")

const maxImageBytes = 20 << 20 // 20 MiB safety cap for proxied images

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
}

// NewClient constructs a MetaTube client with the given base URL, bearer token, and timeout.
func NewClient(baseURL, token string, timeout time.Duration) *Client {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "http://metatube:8080"
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &Client{
		baseURL: base,
		token:   strings.TrimSpace(token),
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
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes))
	if err != nil {
		return nil, "", err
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
	translated, err := c.Translate(ctx, info.Title, cfg.TranslateTarget)
	if err == nil && translated != "" {
		info.Title = translated
	}
}

// ScrapeByNumber searches candidates for number, ranks them by number match and provider priority,
// fetches the top candidate's MovieInfo, optionally translates the title (non-fatal on failure),
// and returns both the selected MovieInfo and sorted Candidates.
func (c *Client) ScrapeByNumber(ctx context.Context, number string, cfg config.MetaTubeConfig) (*ScrapeResult, error) {
	ctx, cancel := withCfgTimeout(ctx, cfg)
	defer cancel()

	candidates, err := c.SearchMovies(ctx, number, "", true)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, ErrNotFound
	}

	sorted := slices.Clone(candidates)
	rankCandidates(sorted, number, cfg.ProviderPriority)

	best := sorted[0]
	info, err := c.GetMovieInfo(ctx, best.Provider, best.ID, true)
	if err != nil {
		return nil, err
	}
	c.maybeTranslateTitle(ctx, info, cfg)

	return &ScrapeResult{
		Movie:      *info,
		Candidates: sorted,
	}, nil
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
