package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/actor"
	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/library"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/go-chi/chi/v5"
	"golang.org/x/text/unicode/norm"
)

type apiKeyCtxKey struct{}

type openAPITokenBucket struct {
	mu       sync.Mutex
	tokens   float64
	capacity float64
	rate     float64 // tokens per second
	last     time.Time
}

func (b *openAPITokenBucket) allow(now time.Time, rpm int) (bool, int) {
	if rpm <= 0 {
		rpm = 60
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	capVal := float64(rpm)
	rateVal := capVal / 60.0
	if b.last.IsZero() || b.capacity != capVal {
		b.capacity = capVal
		b.rate = rateVal
		b.tokens = capVal
		b.last = now
	} else {
		elapsed := now.Sub(b.last).Seconds()
		if elapsed > 0 {
			b.tokens = min(b.capacity, b.tokens+elapsed*b.rate)
			b.last = now
		}
	}
	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return true, 0
	}
	waitSec := int((1.0-b.tokens)/b.rate) + 1
	if waitSec < 1 {
		waitSec = 1
	}
	return false, waitSec
}

type openAPITask struct {
	mu               sync.RWMutex
	TaskID           string         `json:"task_id"`
	KeyID            int64          `json:"key_id"`
	Status           string         `json:"status"` // queued | running | succeeded | failed
	SourceDir        string         `json:"source_dir"`
	TargetDir        string         `json:"target_dir,omitempty"`
	CategoryID       string         `json:"category_id,omitempty"`
	Mode             string         `json:"mode,omitempty"`
	DryRun           bool           `json:"dry_run"`
	CreatedAt        int64          `json:"created_at"`
	StartedAt        int64          `json:"started_at,omitempty"`
	FinishedAt       int64          `json:"finished_at,omitempty"`
	Result           map[string]any `json:"result,omitempty"`
	Error            string         `json:"error,omitempty"`
	WebhookDelivered bool           `json:"webhook_delivered,omitempty"`
	WebhookError     string         `json:"webhook_error,omitempty"`
}

func (t *openAPITask) snapshot() map[string]any {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return map[string]any{
		"task_id":           t.TaskID,
		"key_id":            t.KeyID,
		"status":            t.Status,
		"source_dir":        t.SourceDir,
		"target_dir":        t.TargetDir,
		"category_id":       t.CategoryID,
		"mode":              t.Mode,
		"dry_run":           t.DryRun,
		"created_at":        t.CreatedAt,
		"started_at":        t.StartedAt,
		"finished_at":       t.FinishedAt,
		"result":            t.Result,
		"error":             t.Error,
		"webhook_delivered": t.WebhookDelivered,
		"webhook_error":     t.WebhookError,
	}
}

// --- Open API Key Management (Session Auth) ---

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	items, err := s.db.ListAPIKeys(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.APIKey{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name         string   `json:"name"`
		Scopes       []string `json:"scopes"`
		AllowedDirs  []string `json:"allowed_dirs"`
		RateLimitRPM int      `json:"rate_limit_rpm"`
		ExpiresAt    int64    `json:"expires_at"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "API Key 名称不能为空")
		return
	}
	cfg, err := s.db.LoadConfig(r.Context())
	if err == nil && req.RateLimitRPM <= 0 {
		req.RateLimitRPM = cfg.OpenAPI.DefaultRateLimitRPM
	}
	created, err := s.db.CreateAPIKey(r.Context(), req.Name, req.Scopes, req.AllowedDirs, req.RateLimitRPM, req.ExpiresAt)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, created)
}

func (s *Server) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathInt64(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	if mode == "revoke" {
		err = s.db.RevokeAPIKey(r.Context(), id)
	} else {
		err = s.db.DeleteAPIKey(r.Context(), id)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "API Key 不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.openAPIRateMu.Lock()
	delete(s.openAPIRate, id)
	s.openAPIRateMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- Open API Auth, Scope & Rate Limit Middleware ---

func extractAPIKeyFromRequest(r *http.Request) string {
	if k := strings.TrimSpace(r.Header.Get("X-API-Key")); k != "" {
		return k
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func hasAPIKeyScope(scopes []string, required string) bool {
	req := strings.ToLower(strings.TrimSpace(required))
	if req == "" {
		return true
	}
	for _, s := range scopes {
		norm := strings.ToLower(strings.TrimSpace(s))
		if norm == "*" || norm == "all" || norm == req || strings.HasPrefix(norm, req+":") {
			return true
		}
	}
	return false
}

func (s *Server) allowOpenAPIRequest(key *db.APIKey, cfg config.AppConfig) (bool, int) {
	rpm := key.RateLimitRPM
	if rpm <= 0 {
		rpm = cfg.OpenAPI.DefaultRateLimitRPM
	}
	if rpm <= 0 {
		rpm = 60
	}
	s.openAPIRateMu.Lock()
	b, ok := s.openAPIRate[key.ID]
	if !ok {
		b = &openAPITokenBucket{}
		s.openAPIRate[key.ID] = b
	}
	s.openAPIRateMu.Unlock()
	return b.allow(time.Now(), rpm)
}

func isMetadataScrapeRoute(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	p := strings.TrimRight(r.URL.Path, "/")
	return p == "/api/integrations/metadata/scrape" || p == "/api/integrations/metadata/scrape/extended"
}

func writeMetadataError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]string{
		"code":    code,
		"message": msg,
	})
}

func writeRouteError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	if isMetadataScrapeRoute(r) {
		writeMetadataError(w, status, code, msg)
		return
	}
	writeError(w, status, msg)
}

func (s *Server) requireOpenAPIAuth(requiredScopes ...string) func(http.Handler) http.Handler {
	cleanScopes := make([]string, 0, len(requiredScopes))
	for _, sc := range requiredScopes {
		if t := strings.ToLower(strings.TrimSpace(sc)); t != "" {
			cleanScopes = append(cleanScopes, t)
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isMetadataScrapeRoute(r) {
				w.Header().Set("Cache-Control", "no-store")
			}
			cfg, err := s.db.LoadConfig(r.Context())
			if err != nil {
				writeRouteError(w, r, http.StatusInternalServerError, "scrape_failed", err.Error())
				return
			}
			if !cfg.OpenAPI.Enabled {
				writeRouteError(w, r, http.StatusForbidden, "unauthorized", "Open API 未启用")
				return
			}

			token := extractAPIKeyFromRequest(r)
			key, err := s.db.AuthenticateAPIKey(r.Context(), token)
			if err != nil {
				if errors.Is(err, db.ErrAPIKeyUnauthorized) {
					writeRouteError(w, r, http.StatusUnauthorized, "unauthorized", "无效或已过期的 API Key")
					return
				}
				writeRouteError(w, r, http.StatusInternalServerError, "scrape_failed", err.Error())
				return
			}

			if len(cleanScopes) > 0 {
				allowedScope := false
				for _, reqScope := range cleanScopes {
					if hasAPIKeyScope(key.Scopes, reqScope) {
						allowedScope = true
						break
					}
				}
				if !allowedScope {
					writeRouteError(w, r, http.StatusForbidden, "unauthorized", "API Key 缺少所需权限 scope: "+strings.Join(cleanScopes, " 或 "))
					return
				}
			}

			if allowed, retryAfter := s.allowOpenAPIRequest(key, cfg); !allowed {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				writeRouteError(w, r, http.StatusTooManyRequests, "busy", "请求频率超过限流阈值")
				return
			}

			ctx := context.WithValue(r.Context(), apiKeyCtxKey{}, key)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func openAPIKeyFromCtx(ctx context.Context) *db.APIKey {
	k, _ := ctx.Value(apiKeyCtxKey{}).(*db.APIKey)
	return k
}

// --- Open API Endpoints ---

type integrationMetadataScrapeReq struct {
	Number          string   `json:"number"`
	Filename        string   `json:"filename"`
	URL             string   `json:"url"`
	IncludeImages   bool     `json:"include_images"`
	IncludeHDPoster bool     `json:"include_hd_poster"`
	Translate       *bool    `json:"translate"`
	Providers       []string `json:"providers"`
	NoCache         bool     `json:"no_cache"`
	numberOnly      bool
}

const (
	defaultMaxScrapeReqBytes  = 4 << 10
	extendedMaxScrapeReqBytes = 64 << 10
	maxImageDataStills        = 12
	maxImageDataBytes         = 20 << 20
)

type scrapeTranslatedBy struct {
	Title   *string `json:"title"`
	Outline *string `json:"outline"`
}

type scrapeMetadata struct {
	Title          *string            `json:"title"`
	OriginalTitle  *string            `json:"original_title"`
	Outline        *string            `json:"outline"`
	OriginalPlot   *string            `json:"original_plot"`
	TranslatedBy   scrapeTranslatedBy `json:"translated_by"`
	Actors         []string           `json:"actors"`
	OriginalActors []string           `json:"original_actors"`
	Tags           []string           `json:"tags"`
	Release        *string            `json:"release"`
	Year           *string            `json:"year"`
	Runtime        *string            `json:"runtime"`
	Studio         *string            `json:"studio"`
	Publisher      *string            `json:"publisher"`
	Director       *string            `json:"director"`
	Series         *string            `json:"series"`
	Category       *string            `json:"category"`
	Source         *string            `json:"source"`
	Website        *string            `json:"website"`
	Trailer        *string            `json:"trailer"`
	JavdbID        *string            `json:"javdb_id"`
	DmmCID         *string            `json:"dmm_cid"`
	Rating         *float64           `json:"rating"`
	Votes          *int               `json:"votes"`
	HDPoster       *scrapeHDPoster    `json:"hd_poster,omitempty"`
}

type scrapeHDPoster struct {
	Source string `json:"source"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type scrapeImages struct {
	Cover    *string  `json:"cover"`
	Poster   *string  `json:"poster"`
	HDPoster *string  `json:"hd_poster"`
	Stills   []string `json:"stills"`
}

type scrapeImageData struct {
	Cover    *string   `json:"cover"`
	Poster   *string   `json:"poster"`
	HDPoster *string   `json:"hd_poster"`
	Stills   []*string `json:"stills"`
}

func strPtrOrNil(s string) *string {
	t := strings.TrimSpace(s)
	if t == "" {
		return nil
	}
	return &t
}

func nonNilStringSlice(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return []string{}
	}
	return out
}

func isValidScrapeNumber(num string) bool {
	if len(num) == 0 || len(num) > 80 || strings.HasPrefix(num, ".") || strings.HasSuffix(num, ".") || strings.Contains(num, "..") {
		return false
	}
	hasDigit := false
	for _, r := range num {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return hasDigit
}

func isValidHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	sc := strings.ToLower(u.Scheme)
	return sc == "http" || sc == "https"
}

func lookupSourceID(mv metadata.Movie, names ...string) *string {
	for _, want := range names {
		for k, v := range mv.SourceIDs {
			if strings.EqualFold(strings.TrimSpace(k), want) && strings.TrimSpace(v) != "" {
				return strPtrOrNil(v)
			}
		}
	}
	for _, want := range names {
		if strings.EqualFold(strings.TrimSpace(mv.Provider), want) && strings.TrimSpace(mv.ID) != "" {
			return strPtrOrNil(mv.ID)
		}
	}
	return nil
}

func extractYearStr(releaseDate string) *string {
	s := strings.TrimSpace(releaseDate)
	if len(s) < 4 {
		return nil
	}
	y := s[:4]
	for i := 0; i < 4; i++ {
		if y[i] < '0' || y[i] > '9' {
			return nil
		}
	}
	return &y
}

func inferMetadataCategory(id metadata.NumberIdentity, mv metadata.Movie) *string {
	num := strings.ToUpper(firstNonEmptyStr(mv.Number, id.Canonical))
	switch {
	case id.IsUncensored || strings.EqualFold(mv.Provider, "UNCENSORED"):
		return strPtrOrNil("uncensored")
	case strings.HasPrefix(num, "FC2") || strings.EqualFold(mv.Provider, "FC2"):
		return strPtrOrNil("fc2")
	case strings.EqualFold(mv.Provider, "STASHDB") || strings.EqualFold(mv.Provider, "TPDB"):
		return strPtrOrNil("europe")
	case id.Confidence != "" || mv.Number != "":
		return strPtrOrNil("censored")
	default:
		return nil
	}
}

func buildScrapeMetadata(mv metadata.Movie, id metadata.NumberIdentity, scrapeCfg config.AppConfig) scrapeMetadata {
	actors := nonNilStringSlice(mv.Actors)
	origActors := []string{}
	var titleTrace, summaryTrace *metadata.FieldTrace
	for i := range mv.FieldTraces {
		tr := &mv.FieldTraces[i]
		switch tr.Field {
		case "actors":
			if strings.TrimSpace(tr.OriginalValue) != "" {
				for _, part := range strings.Split(tr.OriginalValue, ",") {
					if t := strings.TrimSpace(part); t != "" {
						origActors = append(origActors, t)
					}
				}
			}
		case "title":
			titleTrace = tr
		case "summary":
			summaryTrace = tr
		}
	}
	if len(origActors) == 0 {
		origActors = slices.Clone(actors)
	}

	var transBy scrapeTranslatedBy
	translatorLabel := firstNonEmptyStr(scrapeCfg.Translator.Provider, "translator")
	if mv.TranslatedTitle != "" || (titleTrace != nil && titleTrace.TranslatedValue != "") {
		if titleTrace != nil && strings.Contains(titleTrace.Reason, "translation supplied by source") {
			transBy.Title = strPtrOrNil("source")
		} else if scrapeCfg.Translator.Enabled {
			transBy.Title = strPtrOrNil(translatorLabel)
		}
	}
	if mv.TranslatedSummary != "" || (summaryTrace != nil && summaryTrace.TranslatedValue != "") {
		if summaryTrace != nil && strings.Contains(summaryTrace.Reason, "translation supplied by source") {
			transBy.Outline = strPtrOrNil("source")
		} else if scrapeCfg.Translator.Enabled {
			transBy.Outline = strPtrOrNil(translatorLabel)
		}
	}

	tags := metadata.UniqueStrings(append(slices.Clone(mv.Genres), mv.Tags...))
	if tags == nil {
		tags = []string{}
	}

	var runtimePtr *string
	if mv.Runtime > 0 {
		rt := strconv.Itoa(mv.Runtime)
		runtimePtr = &rt
	}
	var ratingPtr *float64
	if mv.Score > 0 {
		sc := mv.Score
		ratingPtr = &sc
	}
	var votesPtr *int
	if mv.Votes > 0 {
		v := mv.Votes
		votesPtr = &v
	}

	return scrapeMetadata{
		Title:          strPtrOrNil(firstNonEmptyStr(mv.TranslatedTitle, mv.Title, mv.OriginalTitle)),
		OriginalTitle:  strPtrOrNil(firstNonEmptyStr(mv.OriginalTitle, mv.Title)),
		Outline:        strPtrOrNil(firstNonEmptyStr(mv.TranslatedSummary, mv.Summary, mv.OriginalSummary)),
		OriginalPlot:   strPtrOrNil(firstNonEmptyStr(mv.OriginalSummary, mv.Summary)),
		TranslatedBy:   transBy,
		Actors:         actors,
		OriginalActors: origActors,
		Tags:           tags,
		Release:        strPtrOrNil(mv.ReleaseDate),
		Year:           extractYearStr(mv.ReleaseDate),
		Runtime:        runtimePtr,
		Studio:         strPtrOrNil(mv.Maker),
		Publisher:      strPtrOrNil(mv.Label),
		Director:       strPtrOrNil(mv.Director),
		Series:         strPtrOrNil(mv.Series),
		Category:       inferMetadataCategory(id, mv),
		Source:         strPtrOrNil(mv.Provider),
		Website:        strPtrOrNil(mv.Homepage),
		Trailer:        strPtrOrNil(mv.TrailerURL),
		JavdbID:        lookupSourceID(mv, "JAVDB"),
		DmmCID:         lookupSourceID(mv, "FANZA", "DMM"),
		Rating:         ratingPtr,
		Votes:          votesPtr,
	}
}

func (s *Server) executeMetadataScrapeQueryOnly(
	ctx context.Context,
	cfg config.AppConfig,
	req integrationMetadataScrapeReq,
) (map[string]any, int, string, error) {
	return s.executeMetadataScrapeQueryOnlyWithBudget(ctx, cfg, req, nil)
}

func (s *Server) executeMetadataScrapeQueryOnlyWithBudget(
	ctx context.Context,
	cfg config.AppConfig,
	req integrationMetadataScrapeReq,
	sharedImageBytes *int64,
) (map[string]any, int, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, http.StatusRequestTimeout, "timeout", err
	}
	num := strings.TrimSpace(norm.NFKC.String(req.Number))
	filename := strings.TrimSpace(req.Filename)
	rawURL := strings.TrimSpace(req.URL)
	if num == "" && filename == "" && rawURL == "" {
		return nil, http.StatusBadRequest, "invalid_request", errors.New("number、filename 或 url 至少提供一个")
	}
	if num != "" && !isValidScrapeNumber(num) {
		return nil, http.StatusBadRequest, "invalid_number", errors.New("number 格式无效")
	}
	if rawURL != "" && !isValidHTTPURL(rawURL) {
		return nil, http.StatusBadRequest, "invalid_request", errors.New("url 必须为合法的 http/https 地址")
	}
	if req.numberOnly && !cfg.Scraper.Enabled {
		return nil, http.StatusServiceUnavailable, "source_config", errors.New("请启用全局刮削引擎并配置数据源")
	}

	scrapeCfg := cfg.Clone()
	if req.Translate != nil && !*req.Translate {
		scrapeCfg.Translator.Enabled = false
	}

	eng, err := s.newScraperEngine(scrapeCfg)
	if err != nil {
		return nil, http.StatusServiceUnavailable, "source_config", err
	}

	opts := &scraper.ScrapeOptions{
		Providers:  req.Providers,
		NoCache:    req.NoCache || req.numberOnly,
		OnlineOnly: req.numberOnly,
	}

	var res *metadata.ScrapeResult
	switch {
	case num != "":
		res, err = eng.ScrapeByNumber(ctx, num, opts)
	case rawURL != "":
		res, err = eng.ScrapeURL(ctx, rawURL, opts)
	default:
		res, err = eng.ScrapeFilename(ctx, filename, opts)
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, http.StatusRequestTimeout, "timeout", ctx.Err()
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return nil, http.StatusGatewayTimeout, "timeout", errors.New("获取元数据超时")
	}
	if res != nil && res.Conflict {
		return nil, http.StatusBadGateway, "scrape_failed", errors.New(firstNonEmptyStr(res.ConflictReason, "无法确定影片"))
	}
	if err != nil {
		if errors.Is(err, scraper.ErrNoProviders) {
			return nil, http.StatusServiceUnavailable, "source_config", errors.New("未启用适用的刮削来源")
		}
		if errors.Is(err, metadata.ErrNotFound) {
			return nil, http.StatusNotFound, "not_found", err
		}
		return nil, http.StatusBadGateway, "scrape_failed", err
	}
	if res == nil || firstNonEmptyStr(res.Movie.Title, res.Movie.OriginalTitle) == "" {
		return nil, http.StatusBadGateway, "scrape_failed", errors.New("来源资料不完整")
	}

	mv := res.Movie
	normalizeMovieSlices(&mv)
	warnings := slices.Clone(res.Warnings)
	if warnings == nil {
		warnings = []string{}
	}
	meta := buildScrapeMetadata(mv, res.Identity, scrapeCfg)
	stills := nonNilStringSlice(mv.ExtraFanart)
	images := scrapeImages{
		Cover:  strPtrOrNil(firstNonEmptyStr(mv.CoverURL, mv.BigCoverURL)),
		Poster: strPtrOrNil(mv.PosterURL),
		Stills: stills,
	}
	var hdBytes []byte
	if req.IncludeHDPoster {
		var hdErr error
		hdBytes, meta.HDPoster, hdErr = verifiedHDPoster(ctx, eng, mv)
		if hdErr != nil {
			warnings = append(warnings, "hd_poster: "+hdErr.Error())
		} else {
			images.HDPoster = strPtrOrNil(mv.HDPosterURL)
		}
	}

	out := map[string]any{
		"number":   firstNonEmptyStr(mv.Number, res.Identity.Canonical, num),
		"metadata": meta,
		"images":   images,
		"warnings": warnings,
	}
	if len(mv.FieldTraces) > 0 {
		out["field_traces"] = mv.FieldTraces
	}

	if req.IncludeImages {
		usedBytes := sharedImageBytes
		if usedBytes == nil {
			var localUsed int64
			usedBytes = &localUsed
		}
		fetchSlot := func(slot string, targetURL *string) *string {
			if targetURL == nil || strings.TrimSpace(*targetURL) == "" {
				return nil
			}
			if *usedBytes >= maxImageDataBytes {
				warnings = append(warnings, slot+": skipped after reaching 20 MiB image_data limit")
				return nil
			}
			b := hdBytes
			if slot != "hd_poster" {
				if err := ctx.Err(); err != nil {
					warnings = append(warnings, slot+": "+err.Error())
					return nil
				}
				var ferr error
				b, _, ferr = eng.FetchImage(ctx, *targetURL)
				if ferr == nil && *usedBytes+int64(len(b)) <= maxImageDataBytes {
					_, ferr = artwork.DecodeImage(b)
				}
				if ferr != nil {
					warnings = append(warnings, slot+": "+ferr.Error())
					return nil
				}
			}
			if *usedBytes+int64(len(b)) > maxImageDataBytes {
				*usedBytes = maxImageDataBytes
				warnings = append(warnings, slot+": exceeds 20 MiB image_data limit")
				return nil
			}
			*usedBytes += int64(len(b))
			ct := http.DetectContentType(b)
			dataURL := fmt.Sprintf("data:%s;base64,%s", ct, base64.StdEncoding.EncodeToString(b))
			return &dataURL
		}

		stillLimit := min(len(stills), maxImageDataStills)
		if len(stills) > maxImageDataStills {
			warnings = append(warnings, fmt.Sprintf("stills truncated from %d to %d items", len(stills), maxImageDataStills))
		}
		imgData := scrapeImageData{
			Cover:    fetchSlot("cover", images.Cover),
			Poster:   fetchSlot("poster", images.Poster),
			HDPoster: fetchSlot("hd_poster", images.HDPoster),
			Stills:   make([]*string, stillLimit),
		}
		for i := 0; i < stillLimit; i++ {
			u := stills[i]
			imgData.Stills[i] = fetchSlot(fmt.Sprintf("stills[%d]", i), &u)
		}
		out["image_data"] = imgData
		out["warnings"] = warnings
	}

	return out, http.StatusOK, "", nil
}

// Validate the full image even for URL-only requests. Reuse these exact bytes for embedding.
func verifiedHDPoster(ctx context.Context, eng *scraper.Engine, mv metadata.Movie) ([]byte, *scrapeHDPoster, error) {
	if strings.TrimSpace(mv.HDPosterURL) == "" {
		return nil, nil, errors.New("来源未提供高清海报")
	}
	data, _, err := eng.FetchImage(ctx, mv.HDPosterURL)
	if err != nil {
		return nil, nil, err
	}
	img, err := artwork.DecodeImage(data)
	if err != nil {
		return nil, nil, err
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	minW, minH := 1000, 600
	if h > w {
		minW, minH = minH, minW
	}
	if err := artwork.ValidateHDPoster(img, minW, minH); err != nil {
		return nil, nil, err
	}
	source := mv.Provider
	for _, trace := range mv.FieldTraces {
		if trace.Field == "hd_poster_url" && trace.Provider != "" {
			source = trace.Provider
			break
		}
	}
	return data, &scrapeHDPoster{Source: source, Width: w, Height: h}, nil
}

// The public number-only route has an exact, case-sensitive schema. The extended
// route keeps the filename, URL and provider options used by KuraKeep clients.
func decodeMetadataRequest(body []byte, extended bool, req *integrationMetadataScrapeReq) error {
	if !extended {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			return err
		}
		for k, v := range fields {
			switch k {
			case "number", "include_images", "include_hd_poster", "translate":
				if string(v) == "null" {
					return fmt.Errorf("%s 不能为 null", k)
				}
			default:
				return fmt.Errorf("不支持的参数 %q", k)
			}
		}
		req.numberOnly = true
	}
	if err := json.Unmarshal(body, req); err != nil {
		return err
	}
	if !extended && strings.TrimSpace(req.Number) == "" {
		return errors.New("需要提供番号 number")
	}
	return nil
}

func (s *Server) handleIntegrationMetadataScrape(w http.ResponseWriter, r *http.Request) {
	s.handleMetadataQuery(w, r, false)
}

func (s *Server) handleIntegrationMetadataScrapeExtended(w http.ResponseWriter, r *http.Request) {
	s.handleMetadataQuery(w, r, true)
}

func (s *Server) handleMetadataQuery(w http.ResponseWriter, r *http.Request, extended bool) {
	w.Header().Set("Cache-Control", "no-store")
	if r == nil || r.Body == nil {
		writeMetadataError(w, http.StatusBadRequest, "invalid_request", "请求格式错误")
		return
	}
	if cerr := r.Context().Err(); cerr != nil {
		writeMetadataError(w, http.StatusRequestTimeout, "timeout", cerr.Error())
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeMetadataError(w, http.StatusUnsupportedMediaType, "content_type", "需要 application/json 请求")
		return
	}
	limit := int64(defaultMaxScrapeReqBytes)
	if extended {
		limit = extendedMaxScrapeReqBytes
	}
	rawBody, rerr := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if rerr != nil {
		writeMetadataError(w, http.StatusBadRequest, "invalid_request", "读取请求失败")
		return
	}
	if int64(len(rawBody)) > limit {
		writeMetadataError(w, http.StatusRequestEntityTooLarge, "too_large", "请求体超过大小限制")
		return
	}
	var req integrationMetadataScrapeReq
	if err := decodeMetadataRequest(rawBody, extended, &req); err != nil {
		writeMetadataError(w, http.StatusBadRequest, "invalid_request", "请求格式错误，请核对参数名称与类型。扩展参数请用 /api/integrations/metadata/scrape/extended")
		return
	}
	select {
	case s.metadataSlots <- struct{}{}:
		defer func() { <-s.metadataSlots }()
	default:
		w.Header().Set("Retry-After", "1")
		writeMetadataError(w, http.StatusTooManyRequests, "busy", "已有两项查询正在处理，请稍后重试")
		return
	}
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || r.Context().Err() != nil {
			writeMetadataError(w, http.StatusRequestTimeout, "timeout", err.Error())
			return
		}
		writeMetadataError(w, http.StatusInternalServerError, "scrape_failed", err.Error())
		return
	}
	timeout := min(600, max(1, cfg.Scraper.TimeoutSec))
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(timeout)*time.Second)
	defer cancel()
	payload, status, code, serr := s.executeMetadataScrapeQueryOnly(ctx, cfg, req)
	if serr != nil {
		if code == "" {
			code = "scrape_failed"
		}
		writeMetadataError(w, status, code, serr.Error())
		return
	}
	current, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeMetadataError(w, http.StatusInternalServerError, "scrape_failed", err.Error())
		return
	}
	if !reflect.DeepEqual(current, cfg) {
		writeMetadataError(w, http.StatusConflict, "config_changed", "刮削期间配置发生变化，请重试")
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleIntegrationMetadataBatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Numbers         []string `json:"numbers"`
		IncludeImages   bool     `json:"include_images"`
		IncludeHDPoster bool     `json:"include_hd_poster"`
		Translate       *bool    `json:"translate"`
		Providers       []string `json:"providers"`
		NoCache         bool     `json:"no_cache"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.Numbers) == 0 {
		writeError(w, http.StatusBadRequest, "numbers 不能为空")
		return
	}
	if len(req.Numbers) > 50 {
		writeError(w, http.StatusBadRequest, "单次批量刮削上限为 50 条")
		return
	}
	select {
	case s.metadataSlots <- struct{}{}:
		defer func() { <-s.metadataSlots }()
	default:
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusTooManyRequests, "已有两项查询正在处理，请稍后重试")
		return
	}
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	ctx := r.Context()
	items := make([]map[string]any, 0, len(req.Numbers))
	succeeded, failed := 0, 0
	var batchImageBytes int64
	for _, num := range req.Numbers {
		if ctx.Err() != nil {
			writeError(w, http.StatusRequestTimeout, "请求已取消")
			return
		}
		subReq := integrationMetadataScrapeReq{
			Number:          num,
			IncludeImages:   req.IncludeImages,
			IncludeHDPoster: req.IncludeHDPoster,
			Translate:       req.Translate,
			Providers:       req.Providers,
			NoCache:         req.NoCache,
		}
		payload, _, _, serr := s.executeMetadataScrapeQueryOnlyWithBudget(ctx, cfg, subReq, &batchImageBytes)
		if ctx.Err() != nil {
			writeError(w, http.StatusRequestTimeout, "请求已取消")
			return
		}
		if serr != nil {
			failed++
			items = append(items, map[string]any{
				"number": num,
				"ok":     false,
				"error":  serr.Error(),
			})
			continue
		}
		succeeded++
		payload["ok"] = true
		items = append(items, payload)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"items":     items,
		"total":     len(req.Numbers),
		"succeeded": succeeded,
		"failed":    failed,
	})
}

func (s *Server) handleIntegrationMetadataSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	if query == "" {
		query = strings.TrimSpace(q.Get("query"))
	}
	if query == "" {
		writeError(w, http.StatusBadRequest, "查询关键词 q 不能为空")
		return
	}
	select {
	case s.metadataSlots <- struct{}{}:
		defer func() { <-s.metadataSlots }()
	default:
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusTooManyRequests, "已有两项查询正在处理，请稍后重试")
		return
	}
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	eng, err := s.newScraperEngine(cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	opts := scraper.ScrapeOptions{OnlineOnly: true}
	if prov := strings.TrimSpace(q.Get("provider")); prov != "" {
		opts.Providers = []string{prov}
		opts.Force = true
	} else if rawProvs := strings.TrimSpace(q.Get("providers")); rawProvs != "" {
		for _, p := range strings.Split(rawProvs, ",") {
			if t := strings.TrimSpace(p); t != "" {
				opts.Providers = append(opts.Providers, t)
			}
		}
	}

	cands, traces, err := eng.Search(r.Context(), query, &opts)
	if err != nil && len(cands) == 0 {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if cands == nil {
		cands = []metadata.SearchCandidate{}
	}
	if traces == nil {
		traces = []metadata.ProviderTrace{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  cands,
		"traces": traces,
	})
}

func normalizeSlashPathForAllowlist(raw string) (string, bool) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	if s == "" {
		return "", false
	}
	// Reject explicit parent-directory traversal segments before Clean hides them.
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return "", false
		}
	}
	cleaned := path.Clean(s)
	if cleaned == "." || strings.HasPrefix(cleaned, "..") {
		return "", false
	}
	return cleaned, true
}

func isPathAllowedByDirs(target string, allowedDirs []string) bool {
	if len(allowedDirs) == 0 {
		return true
	}
	cleanTarget, ok := normalizeSlashPathForAllowlist(target)
	if !ok {
		return false
	}
	lowerTarget := strings.ToLower(cleanTarget)
	for _, rawDir := range allowedDirs {
		cleanDir, dirOK := normalizeSlashPathForAllowlist(rawDir)
		if !dirOK {
			continue
		}
		lowerDir := strings.ToLower(strings.TrimRight(cleanDir, "/"))
		if lowerDir == "" {
			if strings.HasPrefix(lowerTarget, "/") {
				return true
			}
			continue
		}
		if lowerTarget == lowerDir || strings.HasPrefix(lowerTarget, lowerDir+"/") {
			return true
		}
	}
	return false
}

func generateOpenAPITaskID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "task_" + hex.EncodeToString(b[:])
}

const (
	openAPITaskTTL  = 24 * time.Hour
	maxOpenAPITasks = 500
)

func (s *Server) pruneOpenAPITasksLocked(now time.Time, maxKeep int) {
	if len(s.openAPITasks) == 0 {
		return
	}
	ttlSec := int64(openAPITaskTTL.Seconds())
	nowUnix := now.Unix()
	for id, t := range s.openAPITasks {
		if t == nil {
			delete(s.openAPITasks, id)
			continue
		}
		t.mu.RLock()
		refTs := max(t.CreatedAt, t.FinishedAt)
		t.mu.RUnlock()
		if nowUnix-refTs >= ttlSec {
			delete(s.openAPITasks, id)
		}
	}
	for len(s.openAPITasks) > maxKeep {
		var (
			victimID       string
			victimFinished bool
			victimCreated  int64
		)
		for id, t := range s.openAPITasks {
			t.mu.RLock()
			finished := t.Status == "succeeded" || t.Status == "failed"
			created := t.CreatedAt
			t.mu.RUnlock()
			if victimID == "" ||
				(finished && !victimFinished) ||
				(finished == victimFinished && created < victimCreated) {
				victimID = id
				victimFinished = finished
				victimCreated = created
			}
		}
		if victimID == "" {
			break
		}
		delete(s.openAPITasks, victimID)
	}
}

func (s *Server) handleIntegrationOrganizeSubmit(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !cfg.OpenAPI.AllowOrganizeSubmit {
		writeError(w, http.StatusForbidden, "当前未开启外部整理提交 (allow_organize_submit)")
		return
	}

	var req struct {
		SourceDir   string `json:"source_dir"`
		TargetDir   string `json:"target_dir"`
		CategoryID  string `json:"category_id"`
		Mode        string `json:"mode"`
		DryRun      *bool  `json:"dry_run"`
		CallbackURL string `json:"callback_url"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	srcDir := strings.TrimSpace(req.SourceDir)
	if srcDir == "" {
		writeError(w, http.StatusBadRequest, "source_dir 不能为空")
		return
	}
	if _, ok := normalizeSlashPathForAllowlist(srcDir); !ok {
		writeError(w, http.StatusBadRequest, "source_dir 路径非法")
		return
	}

	key := openAPIKeyFromCtx(r.Context())
	if key == nil {
		writeError(w, http.StatusUnauthorized, "缺少 API Key 上下文")
		return
	}
	if !isPathAllowedByDirs(srcDir, key.AllowedDirs) {
		writeError(w, http.StatusForbidden, "source_dir 不在 API Key 允许目录范围内")
		return
	}
	if tgtDir := strings.TrimSpace(req.TargetDir); tgtDir != "" {
		if _, ok := normalizeSlashPathForAllowlist(tgtDir); !ok {
			writeError(w, http.StatusBadRequest, "target_dir 路径非法")
			return
		}
		if !isPathAllowedByDirs(tgtDir, key.AllowedDirs) {
			writeError(w, http.StatusForbidden, "target_dir 不在 API Key 允许目录范围内")
			return
		}
	}

	now := time.Now()
	taskID := generateOpenAPITaskID()
	dryRun := cfg.Engine.DryRun
	if req.DryRun != nil {
		dryRun = *req.DryRun
	}
	task := &openAPITask{
		TaskID:     taskID,
		KeyID:      key.ID,
		Status:     "queued",
		SourceDir:  srcDir,
		TargetDir:  strings.TrimSpace(req.TargetDir),
		CategoryID: strings.TrimSpace(req.CategoryID),
		Mode:       strings.TrimSpace(req.Mode),
		DryRun:     dryRun,
		CreatedAt:  now.Unix(),
	}
	s.openAPITasksMu.Lock()
	if s.openAPITasks == nil {
		s.openAPITasks = make(map[string]*openAPITask)
	}
	s.pruneOpenAPITasksLocked(now, maxOpenAPITasks-1)
	s.openAPITasks[taskID] = task
	s.openAPITasksMu.Unlock()

	configuredWebhookURL := strings.TrimSpace(cfg.OpenAPI.WebhookURL)
	customCallbackURL := strings.TrimSpace(req.CallbackURL)
	callbackURL := configuredWebhookURL
	webhookSecret := strings.TrimSpace(cfg.OpenAPI.WebhookSecret)
	trustedConfigured := callbackURL != ""
	if customCallbackURL != "" {
		callbackURL = customCallbackURL
		if configuredWebhookURL == "" || customCallbackURL != configuredWebhookURL {
			// Never leak global WebhookSecret HMAC signature to caller-supplied callback URLs.
			webhookSecret = ""
			trustedConfigured = false
		}
	}

	go s.runIntegrationOrganizeTask(task, dryRun, callbackURL, webhookSecret, trustedConfigured)

	writeJSON(w, http.StatusAccepted, map[string]any{
		"task_id": taskID,
		"status":  "queued",
	})
}

func (s *Server) runIntegrationOrganizeTask(task *openAPITask, dryRun bool, callbackURL, webhookSecret string, trustedConfigured bool) {
	task.mu.Lock()
	task.Status = "running"
	task.StartedAt = time.Now().Unix()
	task.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	rec, err := s.engine.RunScopedOrganize(ctx, engine.ScopedOrganizeRequest{
		SourceDir:  task.SourceDir,
		TargetDir:  task.TargetDir,
		CategoryID: task.CategoryID,
		Mode:       task.Mode,
		DryRun:     dryRun,
		Trigger:    "openapi:" + task.TaskID,
	})

	task.mu.Lock()
	task.FinishedAt = time.Now().Unix()
	if err != nil {
		task.Status = "failed"
		task.Error = err.Error()
	} else {
		task.Status = "succeeded"
		if rec != nil {
			task.Result = map[string]any{
				"run_id":         rec.ID,
				"status":         rec.Status,
				"entries_total":  rec.EntriesTotal,
				"ingested_count": rec.IngestedCount,
				"review_count":   rec.ReviewCount,
				"skipped_count":  rec.SkippedCount,
			}
		}
	}
	task.mu.Unlock()

	if callbackURL != "" {
		payload := task.snapshot()
		payload["event"] = "organize.completed"
		whCtx := ctx
		if trustedConfigured {
			if allowed, ok := parseAllowedOpenAPIWebhookEndpoint(callbackURL); ok {
				whCtx = context.WithValue(ctx, allowedWebhookEndpointKey{}, allowed)
			}
		}
		if derr := sendSignedOpenAPIWebhook(whCtx, callbackURL, webhookSecret, payload); derr != nil {
			task.mu.Lock()
			task.WebhookError = sanitizeOpenAPIWebhookError(derr)
			task.mu.Unlock()
		} else {
			task.mu.Lock()
			task.WebhookDelivered = true
			task.mu.Unlock()
		}
	}
}

type allowedWebhookEndpointKey struct{}

type allowedWebhookEndpoint struct {
	addr netip.Addr
	port string
}

var (
	errWebhookInvalidURL = errors.New("webhook 地址无效或协议不受支持")
	errWebhookBlocked    = errors.New("webhook 目标地址不被允许")
	errWebhookRedirect   = errors.New("webhook 重定向被拒绝")

	openAPIWebhookLookupNetIP func(ctx context.Context, host string) ([]netip.Addr, error)
	openAPIWebhookDialTarget  func(ctx context.Context, network, address string) (net.Conn, error)
)

type webhookHTTPError struct {
	statusCode int
}

func (e webhookHTTPError) Error() string {
	return fmt.Sprintf("webhook HTTP %d", e.statusCode)
}

func parseAllowedOpenAPIWebhookEndpoint(raw string) (allowedWebhookEndpoint, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Opaque != "" || u.User != nil {
		return allowedWebhookEndpoint{}, false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return allowedWebhookEndpoint{}, false
	}
	addr, err := netip.ParseAddr(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), "."))
	if err != nil {
		return allowedWebhookEndpoint{}, false
	}
	unmapped := addr.Unmap()
	if isAlwaysBlockedWebhookIP(unmapped) {
		return allowedWebhookEndpoint{}, false
	}
	port := u.Port()
	if port == "" {
		if scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	return allowedWebhookEndpoint{addr: unmapped, port: port}, true
}

func isAlwaysBlockedWebhookIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	ip := addr.Unmap()
	if ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return true
	}
	return ip.Is4() && (zeroNetPrefix.Contains(ip) || cgnatPrefix.Contains(ip))
}

func validateOpenAPIWebhookURL(u *url.URL, allowed allowedWebhookEndpoint, hasAllowed bool) error {
	if u == nil || u.Opaque != "" || u.User != nil {
		return errWebhookInvalidURL
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return errWebhookInvalidURL
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" {
		return errWebhookInvalidURL
	}
	if host == "localhost" ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") ||
		strings.HasSuffix(host, ".localdomain") {
		return errWebhookBlocked
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		unmapped := ip.Unmap()
		if isAlwaysBlockedWebhookIP(unmapped) {
			return errWebhookBlocked
		}
		if isBlockedRemoteImageIP(unmapped) {
			port := u.Port()
			if port == "" {
				if scheme == "http" {
					port = "80"
				} else {
					port = "443"
				}
			}
			if !(hasAllowed && allowed.addr.IsValid() && unmapped == allowed.addr && port == allowed.port) {
				return errWebhookBlocked
			}
		}
	}
	return nil
}

func sanitizeOpenAPIWebhookError(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, errWebhookBlocked):
		return errWebhookBlocked.Error()
	case errors.Is(err, errWebhookRedirect):
		return errWebhookRedirect.Error()
	case errors.Is(err, errWebhookInvalidURL):
		return errWebhookInvalidURL.Error()
	}
	var httpErr webhookHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.Error()
	}
	return "webhook 请求失败或连接超时"
}

func sendSignedOpenAPIWebhook(ctx context.Context, callbackURL, secret string, payload any) error {
	parsed, err := url.Parse(strings.TrimSpace(callbackURL))
	if err != nil {
		return errWebhookInvalidURL
	}
	allowed, hasAllowed := ctx.Value(allowedWebhookEndpointKey{}).(allowedWebhookEndpoint)
	if err := validateOpenAPIWebhookURL(parsed, allowed, hasAllowed); err != nil {
		return err
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), bytes.NewReader(body))
	if err != nil {
		return errWebhookInvalidURL
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-KuraKeep-Event", "organize.completed")
	if secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write(body)
		req.Header.Set("X-KuraKeep-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}

	redirected := false
	checkDialTarget := func(targetAddr string) error {
		host, port, sErr := net.SplitHostPort(targetAddr)
		if sErr != nil {
			return errWebhookBlocked
		}
		ip, pErr := netip.ParseAddr(host)
		if pErr != nil {
			return errWebhookBlocked
		}
		unmapped := ip.Unmap()
		if isAlwaysBlockedWebhookIP(unmapped) {
			return errWebhookBlocked
		}
		if isBlockedRemoteImageIP(unmapped) {
			if redirected || !(hasAllowed && allowed.addr.IsValid() && unmapped == allowed.addr && port == allowed.port) {
				return errWebhookBlocked
			}
		}
		return nil
	}
	transport := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: func(dctx context.Context, network, address string) (net.Conn, error) {
			if openAPIWebhookLookupNetIP != nil || openAPIWebhookDialTarget != nil {
				host, port, sErr := net.SplitHostPort(address)
				if sErr != nil {
					return nil, errWebhookBlocked
				}
				cleanHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
				var ips []netip.Addr
				if lit, pErr := netip.ParseAddr(cleanHost); pErr == nil {
					ips = []netip.Addr{lit}
				} else if openAPIWebhookLookupNetIP != nil {
					ips, sErr = openAPIWebhookLookupNetIP(dctx, cleanHost)
					if sErr != nil {
						return nil, sErr
					}
				} else {
					ips, sErr = net.DefaultResolver.LookupNetIP(dctx, "ip", cleanHost)
					if sErr != nil {
						return nil, sErr
					}
				}
				if len(ips) == 0 {
					return nil, errWebhookBlocked
				}
				for _, ip := range ips {
					if err := checkDialTarget(net.JoinHostPort(ip.Unmap().String(), port)); err != nil {
						return nil, err
					}
				}
				dialFn := openAPIWebhookDialTarget
				if dialFn == nil {
					d := &net.Dialer{Timeout: 5 * time.Second}
					dialFn = d.DialContext
				}
				var lastErr error
				for _, ip := range ips {
					conn, dErr := dialFn(dctx, network, net.JoinHostPort(ip.Unmap().String(), port))
					if dErr == nil {
						return conn, nil
					}
					lastErr = dErr
				}
				return nil, lastErr
			}
			dialer := &net.Dialer{
				Timeout: 5 * time.Second,
				Control: func(_ string, targetAddr string, _ syscall.RawConn) error {
					return checkDialTarget(targetAddr)
				},
			}
			return dialer.DialContext(dctx, network, address)
		},
	}
	cli := &http.Client{
		Timeout:   10 * time.Second,
		Transport: transport,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			redirected = true
			if len(via) >= 5 {
				return errWebhookRedirect
			}
			if verr := validateOpenAPIWebhookURL(r.URL, allowedWebhookEndpoint{}, false); verr != nil {
				return errWebhookRedirect
			}
			return nil
		},
	}
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return webhookHTTPError{statusCode: resp.StatusCode}
	}
	return nil
}

func (s *Server) handleIntegrationGetTask(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "task id 不能为空")
		return
	}
	callerKey := openAPIKeyFromCtx(r.Context())
	if callerKey == nil {
		writeError(w, http.StatusUnauthorized, "缺少 API Key 上下文")
		return
	}
	s.openAPITasksMu.Lock()
	s.pruneOpenAPITasksLocked(time.Now(), maxOpenAPITasks)
	task, ok := s.openAPITasks[id]
	s.openAPITasksMu.Unlock()
	if !ok || task == nil || task.KeyID != callerKey.ID {
		writeError(w, http.StatusNotFound, "任务不存在")
		return
	}
	writeJSON(w, http.StatusOK, task.snapshot())
}

func (s *Server) handleIntegrationActorsLookup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string   `json:"name"`
		Names []string `json:"names"`
		Query string   `json:"query"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	var targets []string
	if strings.TrimSpace(req.Name) != "" {
		targets = append(targets, strings.TrimSpace(req.Name))
	}
	for _, n := range req.Names {
		if t := strings.TrimSpace(n); t != "" {
			targets = append(targets, t)
		}
	}
	if len(targets) == 0 && strings.TrimSpace(req.Query) != "" {
		targets = append(targets, strings.TrimSpace(req.Query))
	}
	if len(targets) == 0 {
		writeError(w, http.StatusBadRequest, "请提供 name、names 或 query")
		return
	}
	if len(targets) > 50 {
		writeError(w, http.StatusBadRequest, "单次演员查询上限为 50 个")
		return
	}

	seen := make(map[int64]bool)
	results := make([]actor.ActorView, 0)
	for _, q := range targets {
		if r.Context().Err() != nil {
			writeError(w, http.StatusRequestTimeout, "请求已取消")
			return
		}
		found, err := s.actors.ListActors(r.Context(), actor.ListQuery{Query: q, Limit: 20})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		for _, av := range found {
			if !seen[av.ID] {
				seen[av.ID] = true
				results = append(results, av)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": results})
}

// --- Emby Webhook ---

func extractWebhookToken(r *http.Request) string {
	for _, hdr := range []string{"X-Webhook-Secret", "X-Emby-Token"} {
		if v := strings.TrimSpace(r.Header.Get(hdr)); v != "" {
			return v
		}
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	q := r.URL.Query()
	for _, k := range []string{"token", "secret"} {
		if v := strings.TrimSpace(q.Get(k)); v != "" {
			return v
		}
	}
	return ""
}

func constantTimeTokenEqual(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

func (s *Server) handleEmbyWebhook(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	providedToken := extractWebhookToken(r)
	expectedSecret := strings.TrimSpace(cfg.OpenAPI.WebhookSecret)
	if expectedSecret == "" {
		writeError(w, http.StatusUnauthorized, "Webhook 未配置验证密钥")
		return
	}
	if providedToken == "" || !constantTimeTokenEqual(providedToken, expectedSecret) {
		writeError(w, http.StatusUnauthorized, "Webhook 密钥验证失败")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "读取 Webhook 请求体失败")
		return
	}
	if len(body) > 1<<20 {
		writeError(w, http.StatusRequestEntityTooLarge, "Webhook 内容超过 1MB 上限")
		return
	}

	ev, parseErr := emby.ParseWebhookEvent(body)
	eventName := ""
	if parseErr == nil && ev != nil {
		eventName = ev.Event
	}

	if strings.EqualFold(eventName, "library.deleted") {
		delItemID := ""
		if ev.Item != nil {
			delItemID = ev.Item.ID
		}
		delStatus := s.engine.HandleEmbyDeletedWebhook(r.Context(), cfg, ev)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                    true,
			"event":                 ev.Event,
			"item_id":               delItemID,
			"delete_queued":         delStatus.Queued,
			"delete_skipped_reason": delStatus.SkippedReason,
			"circuit_open":          delStatus.CircuitOpen,
		})
		return
	}

	cli := s.embyClientForConfig(cfg)
	var itemID string
	if cli.Configured() {
		itemID, err = cli.HandleWebhookItemAdded(r.Context(), body)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
	}

	q := r.URL.Query()
	actorsTriggered := false
	backfillTriggered := false
	if strings.EqualFold(eventName, "library.new") {
		if parseQueryBool(q.Get("sync_actors")) {
			if s.embyWebhookSyncRunning.CompareAndSwap(false, true) {
				actorsTriggered = true
				webhookItemID := itemID
				go func() {
					defer s.embyWebhookSyncRunning.Store(false)
					_, _ = s.actors.SyncFromLibrary(context.Background())
					_, _ = s.actors.StartEmbyBackfill(context.Background(), actor.EmbyBackfillOptions{
						EmbyItemID:  webhookItemID,
						OnlyMissing: true,
						PushToEmby:  true,
					})
				}()
			}
		}
		if parseQueryBool(q.Get("backfill_missing")) {
			if s.embyWebhookBackfillRunning.CompareAndSwap(false, true) {
				backfillTriggered = true
				go func() {
					defer s.embyWebhookBackfillRunning.Store(false)
					_, _ = s.library.RunBackfill(context.Background(), library.BackfillOptions{Limit: 20})
				}()
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"event":              eventName,
		"item_id":            itemID,
		"actors_triggered":   actorsTriggered,
		"backfill_triggered": backfillTriggered,
	})
}
