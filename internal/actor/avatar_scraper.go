package actor

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/netguard"
	"golang.org/x/net/html"
	"golang.org/x/text/unicode/norm"
)

const (
	// AvatarProviderGfriends scrapes Japanese actress portraits from the gfriends Filetree index.
	AvatarProviderGfriends = "gfriends"
	// AvatarProviderAVBASE scrapes Japanese actress portraits from AVBASE talent search.
	AvatarProviderAVBASE = "avbase"
	// AvatarProviderJAVBUS scrapes Japanese actress portraits from JAVBUS actress search.
	AvatarProviderJAVBUS = "javbus"

	defaultGfriendsJSDelivrTreeURL    = "https://cdn.jsdelivr.net/gh/gfriends/gfriends@master/Filetree.json"
	defaultGfriendsJSDelivrContentDir = "https://cdn.jsdelivr.net/gh/gfriends/gfriends@master/Content"
	defaultGfriendsRawHost            = "https://raw.githubusercontent.com"
	defaultGfriendsTreePath           = "/gfriends/gfriends/master/Filetree.json"
	defaultGfriendsContentDir         = "/gfriends/gfriends/master/Content"
	defaultAVBASEBaseURL              = "https://www.avbase.net"
	defaultJAVBUSBaseURL              = "https://www.javbus.com"

	maxGfriendsCandidatesPerActor = 3
	gfriendsIndexTTL              = 24 * time.Hour
	gfriendsFailCooldown          = 30 * time.Second
	gfriendsMaxJSONBytes          = 32 << 20 // 32 MiB
	maxActorAvatarBytes           = 10 << 20 // 10 MiB
	maxAvatarHTMLBytes            = 4 << 20  // 4 MiB
	maxAvatarRedirects            = 5
	avatarBrowserUA               = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	ensureTotalTimeout            = 20 * time.Second
	ensurePerActorTimeout         = 10 * time.Second
	singleScrapeTimeout           = 20 * time.Second
)

// DefaultAvatarProviders defines the default multi-source lookup order.
var DefaultAvatarProviders = []string{
	AvatarProviderGfriends,
	AvatarProviderJAVBUS,
}

var avatarRetryDelays = []time.Duration{
	300 * time.Millisecond,
	700 * time.Millisecond,
}

var (
	// ErrAvatarScrapeRunning is returned when StartAvatarScrape is invoked while a batch job is already running.
	ErrAvatarScrapeRunning = errors.New("演员头像刮削任务正在运行中")
	// ErrUnsupportedAvatarType indicates that a downloaded image is not JPEG/PNG/WebP/GIF.
	ErrUnsupportedAvatarType = errors.New("不支持的头像图片格式")
)

// AvatarScraperEndpoints overrides upstream avatar endpoints (primarily for unit tests).
type AvatarScraperEndpoints struct {
	GfriendsTreeURL    string
	GfriendsContentURL string
	AVBASEBaseURL      string
	JAVBUSBaseURL      string
	AllowLoopback      bool
}

// ActorAvatarScrapeOptions configures an asynchronous batch actor avatar scrape run.
type ActorAvatarScrapeOptions struct {
	OnlyMissing *bool    `json:"only_missing,omitempty"` // 默认 true
	Limit       int      `json:"limit,omitempty"`
	Providers   []string `json:"providers,omitempty"` // 默认 ["gfriends", "avbase", "javbus"]
	ActorIDs    []int64  `json:"actor_ids,omitempty"`
	PushToEmby  bool     `json:"push_to_emby,omitempty"`
}

// ActorAvatarScrapeStatus reports live progress and results of the batch actor avatar scrape worker.
type ActorAvatarScrapeStatus struct {
	Running    bool     `json:"running"`
	Total      int      `json:"total"`
	Done       int      `json:"done"`
	Scraped    int      `json:"scraped"`
	NotFound   int      `json:"not_found"`
	Failed     int      `json:"failed"`
	EmbyPushed int      `json:"emby_pushed"`
	Errors     []string `json:"errors"`
	StartedAt  int64    `json:"started_at"`
	FinishedAt int64    `json:"finished_at"`
	Current    string   `json:"current"`
	Providers  []string `json:"providers"`
}

// ActorAvatarScrapeResult reports the outcome of scraping a single actor's avatar.
type ActorAvatarScrapeResult struct {
	OK         bool         `json:"ok"`
	Matched    bool         `json:"matched"`
	Provider   string       `json:"provider,omitempty"`
	AvatarURL  string       `json:"avatar_url,omitempty"`
	EmbyPushed bool         `json:"emby_pushed,omitempty"`
	Message    string       `json:"message,omitempty"`
	Actor      *ActorDetail `json:"actor,omitempty"`
}

// SetAvatarScraperEndpoints overrides upstream endpoints used by the avatar scraper (mainly for tests).
func (s *Service) SetAvatarScraperEndpoints(ep AvatarScraperEndpoints) {
	if s == nil {
		return
	}
	s.avatarClientMu.Lock()
	s.avatarEndpoints = ep
	s.avatarClientMu.Unlock()

	s.avatarPoolMu.Lock()
	s.avatarPool = make(map[string]*http.Client)
	s.avatarPoolMu.Unlock()

	s.gfriendsMu.Lock()
	s.gfriendsCache = nil
	s.gfriendsFetched = time.Time{}
	s.gfriendsSource = ""
	s.gfriendsFailedAt = time.Time{}
	s.gfriendsFailKey = ""
	s.gfriendsMu.Unlock()
}

// SetAvatarHTTPClient overrides the HTTP client used by the avatar scraper (mainly for tests).
func (s *Service) SetAvatarHTTPClient(client *http.Client) {
	if s == nil {
		return
	}
	s.avatarClientMu.Lock()
	s.avatarHTTPClient = client
	s.avatarClientMu.Unlock()
}

func (s *Service) avatarConfigSnapshot() (AvatarScraperEndpoints, *http.Client) {
	s.avatarClientMu.RLock()
	ep := s.avatarEndpoints
	cli := s.avatarHTTPClient
	s.avatarClientMu.RUnlock()
	return ep, cli
}

func (s *Service) loadAppConfig(ctx context.Context) config.AppConfig {
	if s != nil && s.loadConfig != nil {
		if cfg, err := s.loadConfig(ctx); err == nil {
			return cfg
		}
	}
	return config.DefaultConfig()
}

func normalizeAvatarProviders(in []string) []string {
	if len(in) == 0 {
		return slices.Clone(DefaultAvatarProviders)
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		p := strings.ToLower(strings.TrimSpace(raw))
		switch p {
		case AvatarProviderGfriends, AvatarProviderAVBASE, AvatarProviderJAVBUS:
			if _, dup := seen[p]; !dup {
				seen[p] = struct{}{}
				out = append(out, p)
			}
		}
	}
	if len(out) == 0 {
		return slices.Clone(DefaultAvatarProviders)
	}
	return out
}

func compactActorKey(raw string) string {
	s := norm.NFKC.String(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isPlaceholderAvatarURL(rawURL string) bool {
	u := strings.ToLower(strings.TrimSpace(rawURL))
	if u == "" {
		return true
	}
	if strings.Contains(u, "nowprinting") ||
		strings.Contains(u, "noimage") ||
		strings.Contains(u, "no_image") ||
		strings.Contains(u, "no-image") ||
		strings.Contains(u, "noavatar") ||
		strings.Contains(u, "no_avatar") ||
		strings.Contains(u, "no-avatar") {
		return true
	}
	base := u
	if parsed, err := url.Parse(u); err == nil && parsed.Path != "" {
		base = strings.ToLower(path.Base(parsed.Path))
	}
	return strings.HasPrefix(base, "default.") ||
		strings.HasPrefix(base, "default_") ||
		strings.HasPrefix(base, "default-") ||
		strings.Contains(base, "_default") ||
		strings.Contains(base, "-default")
}

func isMaleActorRecord(a db.Actor) bool {
	return metadata.IsKnownJAVMaleActor(a.Name)
}

func avatarProviderDisplayName(prov string) string {
	switch strings.ToLower(strings.TrimSpace(prov)) {
	case AvatarProviderGfriends:
		return "Gfriends"
	case AvatarProviderAVBASE:
		return "AVBASE"
	case AvatarProviderJAVBUS:
		return "JAVBUS"
	default:
		return strings.ToUpper(strings.TrimSpace(prov))
	}
}

func (s *Service) tryPushLocalAvatarToEmby(ctx context.Context, cfg config.AppConfig, a db.Actor, overwrite bool) bool {
	if s == nil || s.embyFactory == nil || s.db == nil {
		return false
	}
	client := s.embyFactory(cfg)
	if client == nil || !client.Configured() {
		return false
	}
	if !s.hasLocalAvatar(a.ID, a.AvatarCache) {
		return false
	}
	person, err := s.lookupEmbyPerson(ctx, client, a)
	if err != nil || person == nil || strings.TrimSpace(person.ID) == "" {
		return false
	}
	if !overwrite && person.HasPrimaryImage {
		return false
	}
	data, err := os.ReadFile(s.actorAvatarAbsPath(a.ID, a.AvatarCache))
	if err != nil || len(data) == 0 {
		return false
	}
	ct := http.DetectContentType(data)
	if !strings.HasPrefix(strings.ToLower(ct), "image/") {
		ct = "image/jpeg"
	}
	if err := client.UploadPersonImage(ctx, person.ID, "Primary", data, ct); err != nil {
		return false
	}
	_ = s.db.UpdateActorEmbySync(ctx, a.ID, person.ID, "synced")
	return true
}

// ScrapeActorAvatar immediately scrapes a single actor's portrait across the specified providers,
// downloads & caches it locally, updates the DB record, and returns the detailed result.
func (s *Service) ScrapeActorAvatar(ctx context.Context, actorID int64, providers []string, force bool) (*ActorAvatarScrapeResult, error) {
	return s.ScrapeActorAvatarWithOptions(ctx, actorID, providers, force, false)
}

// ScrapeActorAvatarWithOptions immediately scrapes a single actor's portrait across the specified providers,
// downloads & caches it locally, optionally pushes the cached portrait to Emby, and returns the detailed result.
func (s *Service) ScrapeActorAvatarWithOptions(ctx context.Context, actorID int64, providers []string, force bool, pushToEmby bool) (*ActorAvatarScrapeResult, error) {
	if err := s.ensureDB(); err != nil {
		return nil, err
	}
	if actorID <= 0 {
		return nil, ErrInvalidActorID
	}
	a, err := s.db.GetActor(ctx, actorID)
	if err != nil {
		return nil, err
	}

	if isMaleActorRecord(*a) {
		detail, _ := s.GetActor(ctx, a.ID)
		return &ActorAvatarScrapeResult{
			OK:      true,
			Matched: false,
			Message: "该演员命中常见日区男优名录，已跳过女优头像刮削",
			Actor:   detail,
		}, nil
	}

	cfg := s.loadAppConfig(ctx)
	if !force && s.hasLocalAvatar(a.ID, a.AvatarCache) && strings.TrimSpace(a.AvatarURL) != "" {
		embyPushed := false
		if pushToEmby {
			pushCtx, pushCancel := context.WithTimeout(ctx, singleScrapeTimeout)
			embyPushed = s.tryPushLocalAvatarToEmby(pushCtx, cfg, *a, false)
			pushCancel()
		}
		detail, _ := s.GetActor(ctx, a.ID)
		return &ActorAvatarScrapeResult{
			OK:         true,
			Matched:    true,
			AvatarURL:  a.AvatarURL,
			EmbyPushed: embyPushed,
			Message:    "已有本地头像缓存",
			Actor:      detail,
		}, nil
	}

	provList := normalizeAvatarProviders(providers)
	scrapeCtx, cancel := context.WithTimeout(ctx, singleScrapeTimeout)
	defer cancel()

	matchedProv, matchedURL, imgData, cleanMiss, scrapeErr := s.fetchAvatarAcrossProviders(scrapeCtx, cfg, *a, provList)
	if matchedURL != "" && len(imgData) > 0 {
		if err := s.saveScrapedActorAvatar(ctx, a, matchedURL, imgData); err != nil {
			return nil, err
		}
		embyPushed := false
		if pushToEmby {
			pushCtx, pushCancel := context.WithTimeout(ctx, singleScrapeTimeout)
			embyPushed = s.tryPushLocalAvatarToEmby(pushCtx, cfg, *a, force)
			pushCancel()
		}
		detail, _ := s.GetActor(ctx, a.ID)
		return &ActorAvatarScrapeResult{
			OK:         true,
			Matched:    true,
			Provider:   matchedProv,
			AvatarURL:  matchedURL,
			EmbyPushed: embyPushed,
			Message:    fmt.Sprintf("已从 %s 获取头像", matchedProv),
			Actor:      detail,
		}, nil
	}

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	detail, _ := s.GetActor(ctx, a.ID)
	msg := "未在已启用的数据源中匹配到可用头像"
	if !cleanMiss && scrapeErr != nil {
		msg = fmt.Sprintf("未获取到可用头像 (%v)", scrapeErr)
	}
	return &ActorAvatarScrapeResult{
		OK:      true,
		Matched: false,
		Message: msg,
		Actor:   detail,
	}, nil
}

// StartAvatarScrape starts an asynchronous single-instance batch actor avatar scraping worker.
func (s *Service) StartAvatarScrape(ctx context.Context, opts ActorAvatarScrapeOptions) (ActorAvatarScrapeStatus, error) {
	if err := s.ensureDB(); err != nil {
		return ActorAvatarScrapeStatus{}, err
	}

	providers := normalizeAvatarProviders(opts.Providers)
	onlyMissing := true
	if opts.OnlyMissing != nil {
		onlyMissing = *opts.OnlyMissing
	}

	runCtx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan struct{})

	s.avatarMu.Lock()
	if s.avatarStatus.Running {
		snap := s.copyAvatarStatusLocked()
		s.avatarMu.Unlock()
		cancel()
		return snap, ErrAvatarScrapeRunning
	}
	s.avatarStatus = ActorAvatarScrapeStatus{
		Running:   true,
		Errors:    []string{},
		StartedAt: time.Now().Unix(),
		Providers: slices.Clone(providers),
	}
	s.avatarCancel = cancel
	s.avatarDoneCh = doneCh
	s.avatarMu.Unlock()

	failSetup := func(err error) (ActorAvatarScrapeStatus, error) {
		cancel()
		s.avatarMu.Lock()
		s.avatarStatus.Running = false
		s.avatarStatus.FinishedAt = time.Now().Unix()
		s.avatarStatus.Current = ""
		s.avatarCancel = nil
		s.avatarDoneCh = nil
		snap := s.copyAvatarStatusLocked()
		s.avatarMu.Unlock()
		close(doneCh)
		return snap, err
	}

	cfg := s.loadAppConfig(ctx)
	blacklistSet := s.actorBlacklistSet(ctx)
	var actors []db.Actor
	if len(opts.ActorIDs) > 0 {
		seen := make(map[int64]struct{}, len(opts.ActorIDs))
		for _, id := range opts.ActorIDs {
			if id <= 0 {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			a, err := s.db.GetActor(ctx, id)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return failSetup(err)
			}
			actors = append(actors, *a)
		}
	} else {
		listed, err := s.db.ListActors(ctx, "", "", 0, 0)
		if err != nil {
			return failSetup(err)
		}
		actors = listed
	}

	queue := make([]db.Actor, 0, len(actors))
	for _, a := range actors {
		if isMaleActorRecord(a) || metadata.IsActorBlacklisted(a.Name, blacklistSet) {
			continue
		}
		if onlyMissing && s.hasLocalAvatar(a.ID, a.AvatarCache) {
			continue
		}
		queue = append(queue, a)
	}
	if opts.Limit > 0 && len(queue) > opts.Limit {
		queue = queue[:opts.Limit]
	}

	if len(queue) == 0 {
		return failSetup(nil)
	}

	s.avatarMu.Lock()
	if runCtx.Err() != nil {
		s.avatarMu.Unlock()
		return failSetup(runCtx.Err())
	}
	s.avatarStatus.Total = len(queue)
	snap := s.copyAvatarStatusLocked()
	s.avatarMu.Unlock()

	go s.runAvatarScrape(runCtx, cancel, doneCh, cfg, queue, providers, opts.PushToEmby, onlyMissing)
	return snap, nil
}

// GetAvatarScrapeStatus returns a race-free snapshot of the current or last avatar scrape job.
func (s *Service) GetAvatarScrapeStatus() ActorAvatarScrapeStatus {
	s.avatarMu.Lock()
	defer s.avatarMu.Unlock()
	return s.copyAvatarStatusLocked()
}

// CancelAvatarScrape cancels an active batch avatar scrape job if running.
func (s *Service) CancelAvatarScrape() {
	s.avatarMu.Lock()
	cancel := s.avatarCancel
	s.avatarMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// WaitAvatarScrape blocks until the active batch avatar scrape job completes or ctx is canceled.
func (s *Service) WaitAvatarScrape(ctx context.Context) error {
	s.avatarMu.Lock()
	doneCh := s.avatarDoneCh
	s.avatarMu.Unlock()
	if doneCh == nil {
		return nil
	}
	select {
	case <-doneCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) copyAvatarStatusLocked() ActorAvatarScrapeStatus {
	out := s.avatarStatus
	if s.avatarStatus.Errors == nil {
		out.Errors = []string{}
	} else {
		out.Errors = append([]string(nil), s.avatarStatus.Errors...)
	}
	if s.avatarStatus.Providers == nil {
		out.Providers = []string{}
	} else {
		out.Providers = append([]string(nil), s.avatarStatus.Providers...)
	}
	return out
}

func (s *Service) runAvatarScrape(
	ctx context.Context,
	cancel context.CancelFunc,
	doneCh chan struct{},
	cfg config.AppConfig,
	queue []db.Actor,
	providers []string,
	pushToEmby bool,
	onlyMissing bool,
) {
	defer func() {
		cancel()
		s.avatarMu.Lock()
		s.avatarStatus.Running = false
		s.avatarStatus.Current = ""
		s.avatarStatus.FinishedAt = time.Now().Unix()
		s.avatarCancel = nil
		s.avatarDoneCh = nil
		s.avatarMu.Unlock()
		close(doneCh)
	}()

	blockedProviders := make(map[string]bool)
	recordBlocked := func(prov string, statusCode int) {
		if blockedProviders[prov] {
			return
		}
		blockedProviders[prov] = true
		warn := fmt.Sprintf("%s 返回 HTTP %d，本次任务已自动跳过该源", avatarProviderDisplayName(prov), statusCode)
		s.avatarMu.Lock()
		if len(s.avatarStatus.Errors) < maxSyncErrorsRecorded {
			s.avatarStatus.Errors = append(s.avatarStatus.Errors, warn)
		}
		s.avatarMu.Unlock()
	}

	for _, a := range queue {
		if ctx.Err() != nil {
			return
		}
		s.avatarMu.Lock()
		s.avatarStatus.Current = a.Name
		s.avatarMu.Unlock()

		activeProviders := make([]string, 0, len(providers))
		for _, prov := range providers {
			if !blockedProviders[prov] {
				activeProviders = append(activeProviders, prov)
			}
		}

		var (
			matchedURL string
			imgData    []byte
			cleanMiss  bool
			scrapeErr  error
		)
		if len(activeProviders) > 0 {
			itemCtx, itemCancel := context.WithTimeout(ctx, singleScrapeTimeout)
			_, matchedURL, imgData, cleanMiss, scrapeErr = s.fetchAvatarAcrossProvidersWithCircuit(itemCtx, cfg, a, activeProviders, recordBlocked)
			itemCancel()
		}

		if ctx.Err() != nil {
			return
		}

		var (
			scraped    bool
			notFound   bool
			failed     bool
			embyPushed bool
			errMsg     string
		)
		if matchedURL != "" && len(imgData) > 0 {
			if err := s.saveScrapedActorAvatar(ctx, &a, matchedURL, imgData); err != nil {
				failed = true
				errMsg = fmt.Sprintf("%s: %v", a.Name, err)
			} else {
				scraped = true
				if pushToEmby && ctx.Err() == nil {
					pushCtx, pushCancel := context.WithTimeout(ctx, singleScrapeTimeout)
					embyPushed = s.tryPushLocalAvatarToEmby(pushCtx, cfg, a, !onlyMissing)
					pushCancel()
				}
			}
		} else if cleanMiss {
			notFound = true
		} else if len(activeProviders) == 0 {
			failed = true
		} else if scrapeErr != nil {
			failed = true
			if !isAvatarProviderBlockedErr(scrapeErr) {
				errMsg = fmt.Sprintf("%s: %v", a.Name, scrapeErr)
			}
		} else {
			notFound = true
		}

		s.avatarMu.Lock()
		s.avatarStatus.Done++
		switch {
		case scraped:
			s.avatarStatus.Scraped++
			if embyPushed {
				s.avatarStatus.EmbyPushed++
			}
		case notFound:
			s.avatarStatus.NotFound++
		case failed:
			s.avatarStatus.Failed++
			if errMsg != "" && len(s.avatarStatus.Errors) < maxSyncErrorsRecorded {
				s.avatarStatus.Errors = append(s.avatarStatus.Errors, errMsg)
			}
		}
		s.avatarMu.Unlock()
	}
}

// EnsureActorsAvatars ensures that every actor in names has a DB record and cached local avatar
// during movie ingest / rescrape. It prefers non-placeholder URLs from hints before falling back
// to multi-source scraping (gfriends -> avbase -> javbus). All errors are swallowed and bounded
// by a 20s overall / 10s per-actor budget so callers are never blocked indefinitely.
// Returns normalized actor name -> final avatar_url for NFO <actor><thumb> rendering.
func (s *Service) EnsureActorsAvatars(ctx context.Context, names []string, hints map[string]string) map[string]string {
	if s == nil || s.db == nil || len(names) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	hintByNorm := make(map[string]string, len(hints))
	for k, v := range hints {
		u := strings.TrimSpace(v)
		if isPlaceholderAvatarURL(u) {
			continue
		}
		if normName := db.NormalizeActorName(k); normName != "" {
			if _, exists := hintByNorm[normName]; !exists {
				hintByNorm[normName] = u
			}
		}
	}

	totalCtx, totalCancel := context.WithTimeout(ctx, ensureTotalTimeout)
	defer totalCancel()

	cfg := s.loadAppConfig(totalCtx)
	blacklistSet := s.actorBlacklistSet(totalCtx)
	cleanNames := cleanUniqueActorNames(names)
	out := make(map[string]string, len(cleanNames))

	for _, name := range cleanNames {
		if metadata.IsKnownJAVMaleActor(name) || metadata.IsActorBlacklisted(name, blacklistSet) {
			continue
		}
		normName := db.NormalizeActorName(name)
		if normName == "" {
			continue
		}
		a, err := s.resolveOrCreateActor(totalCtx, name)
		if err != nil || a == nil {
			// Even if DB failed, return non-placeholder hint for NFO if present.
			if h := hintByNorm[normName]; h != "" {
				out[normName] = h
			}
			continue
		}

		existingURL := strings.TrimSpace(a.AvatarURL)
		if s.hasLocalAvatar(a.ID, a.AvatarCache) && existingURL != "" {
			out[normName] = existingURL
			continue
		}

		if totalCtx.Err() != nil {
			if existingURL != "" {
				out[normName] = existingURL
			} else if h := hintByNorm[normName]; h != "" {
				out[normName] = h
			}
			continue
		}

		actorCtx, actorCancel := context.WithTimeout(totalCtx, ensurePerActorTimeout)

		// 1. Prefer movie-provided hint URL (if non-placeholder).
		var savedURL string
		hintURL := strings.TrimSpace(hints[name])
		if isPlaceholderAvatarURL(hintURL) {
			hintURL = hintByNorm[normName]
		}
		if hintURL == "" && !isPlaceholderAvatarURL(existingURL) {
			hintURL = existingURL
		}
		if !isPlaceholderAvatarURL(hintURL) {
			if data, dlErr := s.downloadAvatarImage(actorCtx, cfg, hintURL); dlErr == nil && len(data) > 0 {
				if saveErr := s.saveScrapedActorAvatar(totalCtx, a, hintURL, data); saveErr == nil {
					savedURL = hintURL
				}
			}
		}

		// 2. Fallback to multi-source scraping (gfriends -> javbus).
		if savedURL == "" && actorCtx.Err() == nil {
			_, matchedURL, imgData, _, _ := s.fetchAvatarAcrossProviders(actorCtx, cfg, *a, DefaultAvatarProviders)
			if matchedURL != "" && len(imgData) > 0 {
				if saveErr := s.saveScrapedActorAvatar(totalCtx, a, matchedURL, imgData); saveErr == nil {
					savedURL = matchedURL
				}
			}
		}
		actorCancel()

		if savedURL != "" {
			if totalCtx.Err() == nil {
				pushCtx, pushCancel := context.WithTimeout(totalCtx, 3*time.Second)
				_ = s.tryPushLocalAvatarToEmby(pushCtx, cfg, *a, false)
				pushCancel()
			}
			out[normName] = savedURL
		} else if existingURL != "" {
			out[normName] = existingURL
		}
	}

	if len(out) == 0 {
		return nil
	}
	return out
}

// EnsureActorsAvatarsAsync immediately resolves known/cached actor avatar URLs (DB, movie hints,
// or already-cached Gfriends index) without blocking on external network requests, so movie ingest,
// review approval, and rescrape HTTP endpoints stay fast while missing portraits are fetched and
// cached in the background under bgCtx.
func (s *Service) EnsureActorsAvatarsAsync(bgCtx, reqCtx context.Context, names []string, hints map[string]string) map[string]string {
	if s == nil || s.db == nil || len(names) == 0 {
		return nil
	}
	if reqCtx == nil {
		reqCtx = context.Background()
	}
	if bgCtx == nil {
		bgCtx = context.Background()
	}

	hintByNorm := make(map[string]string, len(hints))
	hintsCopy := make(map[string]string, len(hints))
	for k, v := range hints {
		u := strings.TrimSpace(v)
		if isPlaceholderAvatarURL(u) {
			continue
		}
		hintsCopy[k] = u
		if normName := db.NormalizeActorName(k); normName != "" {
			if _, exists := hintByNorm[normName]; !exists {
				hintByNorm[normName] = u
			}
		}
	}

	cfg := s.loadAppConfig(reqCtx)
	blacklistSet := s.actorBlacklistSet(reqCtx)
	mirrors := s.resolveGfriendsEndpoints(cfg)
	cachedIdx := s.getCachedGfriendsIndex(gfriendsMirrorsKey(mirrors))
	defaultContentBase := ""
	if len(mirrors) > 0 {
		defaultContentBase = mirrors[0].contentBase
	}

	cleanNames := cleanUniqueActorNames(names)
	out := make(map[string]string, len(cleanNames))
	missing := make([]string, 0, len(cleanNames))

	for _, name := range cleanNames {
		if metadata.IsKnownJAVMaleActor(name) || metadata.IsActorBlacklisted(name, blacklistSet) {
			continue
		}
		normName := db.NormalizeActorName(name)
		if normName == "" {
			continue
		}
		a, err := s.resolveOrCreateActor(reqCtx, name)
		if err != nil || a == nil {
			if h := hintByNorm[normName]; h != "" {
				out[normName] = h
			}
			continue
		}

		existingURL := strings.TrimSpace(a.AvatarURL)
		hasCache := s.hasLocalAvatar(a.ID, a.AvatarCache)

		if existingURL != "" {
			out[normName] = existingURL
		} else if h := strings.TrimSpace(hintsCopy[name]); h != "" {
			out[normName] = h
		} else if h := hintByNorm[normName]; h != "" {
			out[normName] = h
		} else if cachedIdx != nil && defaultContentBase != "" {
			if matched := matchGfriendsIndex(*a, cachedIdx, defaultContentBase); matched != "" {
				out[normName] = matched
			}
		}

		if !hasCache || existingURL == "" {
			missing = append(missing, name)
		}
	}

	if len(missing) > 0 && bgCtx.Err() == nil {
		sem := s.bgAvatarSem
		if sem == nil {
			sem = make(chan struct{}, 2)
		}
		s.bgAvatarWG.Add(1)
		go func(missingNames []string, hintMap map[string]string) {
			defer s.bgAvatarWG.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-bgCtx.Done():
				return
			}
			if bgCtx.Err() != nil {
				return
			}
			_ = s.EnsureActorsAvatars(bgCtx, missingNames, hintMap)
		}(missing, hintsCopy)
	}

	if len(out) == 0 {
		return nil
	}
	return out
}

// WaitBackgroundAvatars blocks until all background actor avatar fetches spawned by
// EnsureActorsAvatarsAsync have exited.
func (s *Service) WaitBackgroundAvatars() {
	if s == nil {
		return
	}
	s.bgAvatarWG.Wait()
}

func matchGfriendsIndex(a db.Actor, idx *gfriendsIndex, contentBase string) string {
	cands := matchGfriendsCandidates(a, idx)
	if len(cands) == 0 {
		return ""
	}
	return buildGfriendsImageURL(contentBase, cands[0])
}

func matchGfriendsCandidates(a db.Actor, idx *gfriendsIndex) []gfriendsCandidate {
	if idx == nil {
		return nil
	}
	names := append([]string{a.Name}, a.Aliases...)
	seen := make(map[string]struct{}, maxGfriendsCandidatesPerActor)
	out := make([]gfriendsCandidate, 0, maxGfriendsCandidatesPerActor)
	addList := func(list []gfriendsCandidate) {
		for _, cand := range list {
			key := cand.company + "/" + cand.filePart
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, cand)
		}
	}
	for _, raw := range names {
		if nk := db.NormalizeActorName(raw); nk != "" {
			if list, ok := idx.byNorm[nk]; ok {
				addList(list)
			}
		}
		if ck := compactActorKey(raw); ck != "" {
			if list, ok := idx.byCompact[ck]; ok {
				addList(list)
			}
		}
	}
	return out
}

// IsKnownActressInCache reports whether name matches an entry in the locally cached
// Gfriends Filetree index without making any network requests. Known male actors always return false.
func (s *Service) IsKnownActressInCache(name string) bool {
	if s == nil {
		return false
	}
	if metadata.IsKnownJAVMaleActor(name) {
		return false
	}
	nk := db.NormalizeActorName(name)
	ck := compactActorKey(name)
	if nk == "" && ck == "" {
		return false
	}
	cfg := s.loadAppConfig(context.Background())
	mirrors := s.resolveGfriendsEndpoints(cfg)
	idx := s.getCachedGfriendsIndex(gfriendsMirrorsKey(mirrors))
	if idx == nil {
		s.gfriendsMu.Lock()
		if s.gfriendsCache != nil && time.Since(s.gfriendsFetched) < gfriendsIndexTTL {
			idx = s.gfriendsCache
		}
		s.gfriendsMu.Unlock()
	}
	if idx == nil {
		return false
	}
	if nk != "" {
		if list, ok := idx.byNorm[nk]; ok && len(list) > 0 {
			return true
		}
	}
	if ck != "" {
		if list, ok := idx.byCompact[ck]; ok && len(list) > 0 {
			return true
		}
	}
	return false
}

func (s *Service) getCachedGfriendsIndex(treeURL string) *gfriendsIndex {
	s.gfriendsMu.Lock()
	if s.gfriendsCache != nil && s.gfriendsSource == treeURL && time.Since(s.gfriendsFetched) < gfriendsIndexTTL {
		idx := s.gfriendsCache
		s.gfriendsMu.Unlock()
		return idx
	}
	s.gfriendsMu.Unlock()

	diskPath := filepath.Join(s.dataDir, "actors", "gfriends_filetree.json")
	st, err := os.Stat(diskPath)
	if err != nil || st.IsDir() || st.Size() == 0 || time.Since(st.ModTime()) >= gfriendsIndexTTL {
		return nil
	}
	raw, err := os.ReadFile(diskPath)
	if err != nil || len(raw) == 0 {
		return nil
	}
	parsed, err := parseGfriendsFiletree(raw)
	if err != nil {
		return nil
	}
	s.gfriendsMu.Lock()
	if s.gfriendsCache == nil || s.gfriendsSource != treeURL || time.Since(s.gfriendsFetched) >= gfriendsIndexTTL {
		s.gfriendsCache = parsed
		s.gfriendsFetched = time.Now()
		s.gfriendsSource = treeURL
	}
	idx := s.gfriendsCache
	s.gfriendsMu.Unlock()
	return idx
}

func (s *Service) resolveOrCreateActor(ctx context.Context, rawName string) (*db.Actor, error) {
	name := strings.TrimSpace(rawName)
	normName := db.NormalizeActorName(name)
	if normName == "" {
		return nil, ErrActorNameEmpty
	}
	if a, err := s.db.GetActorByName(ctx, name); err == nil && a != nil {
		return a, nil
	}
	// Check existing alias match before creating a new canonical record.
	if cands, err := s.db.ListActors(ctx, name, "", 50, 0); err == nil {
		for i := range cands {
			if cands[i].NormalizedName == normName {
				return &cands[i], nil
			}
			for _, al := range cands[i].Aliases {
				if db.NormalizeActorName(al) == normName {
					return &cands[i], nil
				}
			}
		}
	}
	created := &db.Actor{Name: name}
	if err := s.db.UpsertActor(ctx, created); err != nil {
		return nil, err
	}
	return s.db.GetActor(ctx, created.ID)
}

func (s *Service) saveScrapedActorAvatar(ctx context.Context, a *db.Actor, avatarURL string, data []byte) error {
	if a == nil || a.ID <= 0 {
		return ErrInvalidActorID
	}
	if err := s.writeActorAvatar(a.ID, data); err != nil {
		return err
	}
	a.AvatarURL = strings.TrimSpace(avatarURL)
	a.AvatarCache = s.actorAvatarRelPath(a.ID)
	return s.db.UpsertActor(ctx, a)
}

// CacheActorAvatar writes validated image bytes to the local actor avatar cache and updates DB avatar_cache.
func (s *Service) CacheActorAvatar(ctx context.Context, actorID int64, avatarURL string, data []byte) error {
	if err := s.ensureDB(); err != nil {
		return err
	}
	if actorID <= 0 {
		return ErrInvalidActorID
	}
	if _, ok := safeAvatarMIME(data); !ok {
		return ErrUnsupportedAvatarType
	}
	a, err := s.db.GetActor(ctx, actorID)
	if err != nil {
		return err
	}
	if err := s.writeActorAvatar(a.ID, data); err != nil {
		return err
	}
	a.AvatarCache = s.actorAvatarRelPath(a.ID)
	if strings.TrimSpace(a.AvatarURL) == "" && strings.TrimSpace(avatarURL) != "" {
		a.AvatarURL = strings.TrimSpace(avatarURL)
	}
	return s.db.UpsertActor(ctx, a)
}

// DownloadRemoteAvatar downloads and validates a remote avatar image honoring cfg.Scraper.ProxyURL and SSRF protection.
func (s *Service) DownloadRemoteAvatar(ctx context.Context, rawURL string) ([]byte, error) {
	cfg := s.loadAppConfig(ctx)
	return s.downloadAvatarImage(ctx, cfg, rawURL)
}

func (s *Service) fetchAvatarAcrossProviders(
	ctx context.Context,
	cfg config.AppConfig,
	a db.Actor,
	providers []string,
) (provider, matchedURL string, imgBytes []byte, cleanMiss bool, lastErr error) {
	return s.fetchAvatarAcrossProvidersWithCircuit(ctx, cfg, a, providers, nil)
}

func (s *Service) fetchAvatarAcrossProvidersWithCircuit(
	ctx context.Context,
	cfg config.AppConfig,
	a db.Actor,
	providers []string,
	onBlocked func(provider string, statusCode int),
) (provider, matchedURL string, imgBytes []byte, cleanMiss bool, lastErr error) {
	notifyBlocked := func(prov string, err error) {
		if onBlocked == nil {
			return
		}
		var httpErr *avatarHTTPError
		if errors.As(err, &httpErr) && (httpErr.StatusCode == http.StatusForbidden || httpErr.StatusCode == http.StatusTooManyRequests) {
			onBlocked(prov, httpErr.StatusCode)
		}
	}

	for _, prov := range providers {
		if ctx.Err() != nil {
			return "", "", nil, false, ctx.Err()
		}
		switch prov {
		case AvatarProviderGfriends:
			cands, mirrors, err := s.lookupGfriendsCandidates(ctx, cfg, a)
			if err != nil {
				if ctx.Err() != nil {
					return "", "", nil, false, ctx.Err()
				}
				notifyBlocked(prov, err)
				lastErr = err
				continue
			}
			if len(cands) == 0 || len(mirrors) == 0 {
				cleanMiss = true
				continue
			}
			for _, cand := range cands {
				for _, mirror := range mirrors {
					if ctx.Err() != nil {
						return "", "", nil, false, ctx.Err()
					}
					candURL := buildGfriendsImageURL(mirror.contentBase, cand)
					if isPlaceholderAvatarURL(candURL) {
						continue
					}
					data, dlErr := s.downloadAvatarImage(ctx, cfg, candURL)
					if dlErr == nil && len(data) > 0 {
						return prov, candURL, data, false, nil
					}
					if ctx.Err() != nil {
						return "", "", nil, false, ctx.Err()
					}
					lastErr = dlErr
				}
			}
		case AvatarProviderAVBASE:
			candURL, err := s.lookupAVBASEAvatar(ctx, cfg, a)
			if err != nil {
				if ctx.Err() != nil {
					return "", "", nil, false, ctx.Err()
				}
				notifyBlocked(prov, err)
				lastErr = err
				continue
			}
			if isPlaceholderAvatarURL(candURL) {
				cleanMiss = true
				continue
			}
			data, dlErr := s.downloadAvatarImage(ctx, cfg, candURL)
			if dlErr != nil {
				if ctx.Err() != nil {
					return "", "", nil, false, ctx.Err()
				}
				lastErr = dlErr
				continue
			}
			return prov, candURL, data, false, nil
		case AvatarProviderJAVBUS:
			candURL, err := s.lookupJAVBUSAvatar(ctx, cfg, a)
			if err != nil {
				if ctx.Err() != nil {
					return "", "", nil, false, ctx.Err()
				}
				notifyBlocked(prov, err)
				lastErr = err
				continue
			}
			if isPlaceholderAvatarURL(candURL) {
				cleanMiss = true
				continue
			}
			data, dlErr := s.downloadAvatarImage(ctx, cfg, candURL)
			if dlErr != nil {
				if ctx.Err() != nil {
					return "", "", nil, false, ctx.Err()
				}
				lastErr = dlErr
				continue
			}
			return prov, candURL, data, false, nil
		default:
			continue
		}
	}
	return "", "", nil, cleanMiss, lastErr
}

// ---- Provider 1: Gfriends ---------------------------------------------------

type gfriendsFiletree struct {
	Content map[string]map[string]string `json:"Content"`
}

type gfriendsMirror struct {
	treeURL     string
	contentBase string
}

type gfriendsCandidate struct {
	company  string
	filePart string
	query    string
	hasQuery bool
	isAIFix  bool
	ts       int64
}

type gfriendsIndex struct {
	byNorm    map[string][]gfriendsCandidate
	byCompact map[string][]gfriendsCandidate
}

func gfriendsMirrorsKey(mirrors []gfriendsMirror) string {
	parts := make([]string, 0, len(mirrors))
	for _, m := range mirrors {
		parts = append(parts, m.treeURL)
	}
	return strings.Join(parts, "|")
}

func (s *Service) resolveGfriendsEndpoints(cfg config.AppConfig) []gfriendsMirror {
	ep, _ := s.avatarConfigSnapshot()
	if strings.TrimSpace(ep.GfriendsTreeURL) != "" {
		treeURL := strings.TrimSpace(ep.GfriendsTreeURL)
		contentBase := ""
		if strings.TrimSpace(ep.GfriendsContentURL) != "" {
			contentBase = strings.TrimRight(strings.TrimSpace(ep.GfriendsContentURL), "/")
		} else if u, err := url.Parse(treeURL); err == nil {
			u.Path = path.Join(path.Dir(u.Path), "Content")
			u.RawQuery = ""
			u.Fragment = ""
			contentBase = strings.TrimRight(u.String(), "/")
		}
		return []gfriendsMirror{{treeURL: treeURL, contentBase: contentBase}}
	}
	jsdelivr := gfriendsMirror{
		treeURL:     defaultGfriendsJSDelivrTreeURL,
		contentBase: defaultGfriendsJSDelivrContentDir,
	}
	if custom := strings.TrimRight(strings.TrimSpace(cfg.Subtitle.GitHubRawBaseURL), "/"); custom != "" {
		return []gfriendsMirror{
			{
				treeURL:     custom + defaultGfriendsTreePath,
				contentBase: custom + defaultGfriendsContentDir,
			},
			jsdelivr,
		}
	}
	return []gfriendsMirror{
		jsdelivr,
		{
			treeURL:     defaultGfriendsRawHost + defaultGfriendsTreePath,
			contentBase: defaultGfriendsRawHost + defaultGfriendsContentDir,
		},
	}
}

func (s *Service) lookupGfriendsCandidates(ctx context.Context, cfg config.AppConfig, a db.Actor) ([]gfriendsCandidate, []gfriendsMirror, error) {
	mirrors := s.resolveGfriendsEndpoints(cfg)
	idx, err := s.getGfriendsIndex(ctx, cfg, mirrors)
	if err != nil {
		return nil, mirrors, err
	}
	if idx == nil {
		return nil, mirrors, nil
	}
	return matchGfriendsCandidates(a, idx), mirrors, nil
}

func (s *Service) getGfriendsIndex(ctx context.Context, cfg config.AppConfig, mirrors []gfriendsMirror) (*gfriendsIndex, error) {
	diskPath := filepath.Join(s.dataDir, "actors", "gfriends_filetree.json")
	sourceKey := gfriendsMirrorsKey(mirrors)
	failKey := sourceKey + "|" + strings.TrimSpace(cfg.Scraper.ProxyURL)

	for {
		s.gfriendsMu.Lock()
		if s.gfriendsCache != nil && s.gfriendsSource == sourceKey && time.Since(s.gfriendsFetched) < gfriendsIndexTTL {
			idx := s.gfriendsCache
			s.gfriendsMu.Unlock()
			return idx, nil
		}
		if s.gfriendsFailKey == failKey && time.Since(s.gfriendsFailedAt) < gfriendsFailCooldown {
			s.gfriendsMu.Unlock()
			return nil, errors.New("gfriends 索引最近拉取失败，跳过重复请求")
		}
		if waitCh := s.gfriendsLoading; waitCh != nil {
			s.gfriendsMu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		loadCh := make(chan struct{})
		s.gfriendsLoading = loadCh
		s.gfriendsMu.Unlock()

		var (
			idx     *gfriendsIndex
			loadErr error
		)
		func() {
			defer func() {
				s.gfriendsMu.Lock()
				if loadErr == nil && idx != nil {
					s.gfriendsCache = idx
					s.gfriendsFetched = time.Now()
					s.gfriendsSource = sourceKey
					s.gfriendsFailedAt = time.Time{}
					s.gfriendsFailKey = ""
				} else if loadErr != nil {
					s.gfriendsFailedAt = time.Now()
					s.gfriendsFailKey = failKey
				}
				s.gfriendsLoading = nil
				close(loadCh)
				s.gfriendsMu.Unlock()
			}()

			// Try fresh disk cache first.
			if st, err := os.Stat(diskPath); err == nil && !st.IsDir() && st.Size() > 0 && time.Since(st.ModTime()) < gfriendsIndexTTL {
				if raw, rerr := os.ReadFile(diskPath); rerr == nil && len(raw) > 0 {
					if parsed, perr := parseGfriendsFiletree(raw); perr == nil {
						idx = parsed
						return
					}
				}
			}

			var (
				raw     []byte
				parsed  *gfriendsIndex
				lastErr error
			)
			for _, m := range mirrors {
				if ctx.Err() != nil {
					loadErr = ctx.Err()
					return
				}
				fetched, ferr := s.fetchBytes(ctx, cfg, m.treeURL, gfriendsMaxJSONBytes, nil)
				if ferr != nil {
					lastErr = ferr
					continue
				}
				p, perr := parseGfriendsFiletree(fetched)
				if perr != nil {
					lastErr = perr
					continue
				}
				raw = fetched
				parsed = p
				lastErr = nil
				break
			}
			if parsed == nil {
				// Stale disk fallback if all remote mirrors fail.
				if staleRaw, rerr := os.ReadFile(diskPath); rerr == nil && len(staleRaw) > 0 {
					if p, perr := parseGfriendsFiletree(staleRaw); perr == nil {
						idx = p
						return
					}
				}
				if lastErr == nil {
					lastErr = errors.New("未配置可用的 Gfriends 镜像地址")
				}
				loadErr = lastErr
				return
			}
			idx = parsed

			if mkErr := os.MkdirAll(filepath.Dir(diskPath), 0o755); mkErr == nil {
				tmpPath := diskPath + ".tmp"
				if wErr := os.WriteFile(tmpPath, raw, 0o644); wErr == nil {
					_ = os.Rename(tmpPath, diskPath)
				}
			}
		}()

		if loadErr != nil {
			return nil, loadErr
		}
		return idx, nil
	}
}

func insertGfriendsCandidate(list []gfriendsCandidate, cand gfriendsCandidate) []gfriendsCandidate {
	for i, existing := range list {
		if existing.company == cand.company && existing.filePart == cand.filePart {
			if gfriendsCandidateBetter(cand, existing) {
				list[i] = cand
				sort.Slice(list, func(a, b int) bool { return gfriendsCandidateBetter(list[a], list[b]) })
			}
			return list
		}
	}
	list = append(list, cand)
	sort.Slice(list, func(a, b int) bool { return gfriendsCandidateBetter(list[a], list[b]) })
	if len(list) > maxGfriendsCandidatesPerActor {
		list = list[:maxGfriendsCandidatesPerActor]
	}
	return list
}

func parseGfriendsFiletree(raw []byte) (*gfriendsIndex, error) {
	var tree gfriendsFiletree
	if err := json.Unmarshal(raw, &tree); err != nil {
		return nil, fmt.Errorf("解析 Gfriends Filetree.json 失败: %w", err)
	}
	idx := &gfriendsIndex{
		byNorm:    make(map[string][]gfriendsCandidate, 4096),
		byCompact: make(map[string][]gfriendsCandidate, 4096),
	}
	for company, files := range tree.Content {
		comp := strings.TrimSpace(company)
		if comp == "" {
			continue
		}
		for fileKey, fileVal := range files {
			keyName := strings.TrimSpace(fileKey)
			val := strings.TrimSpace(fileVal)
			if keyName == "" || val == "" {
				continue
			}
			filePart, queryPart, hasQuery := strings.Cut(val, "?")
			filePart = strings.TrimSpace(filePart)
			if filePart == "" {
				continue
			}
			ext := path.Ext(keyName)
			base := strings.TrimSpace(strings.TrimSuffix(keyName, ext))
			if base == "" {
				continue
			}
			cand := gfriendsCandidate{
				company:  comp,
				filePart: filePart,
				query:    strings.TrimSpace(queryPart),
				hasQuery: hasQuery && strings.TrimSpace(queryPart) != "",
				isAIFix:  strings.Contains(strings.ToLower(filePart), "ai-fix"),
				ts:       parseGfriendsTimestamp(queryPart),
			}
			if nk := db.NormalizeActorName(base); nk != "" {
				idx.byNorm[nk] = insertGfriendsCandidate(idx.byNorm[nk], cand)
			}
			if ck := compactActorKey(base); ck != "" {
				idx.byCompact[ck] = insertGfriendsCandidate(idx.byCompact[ck], cand)
			}
		}
	}
	return idx, nil
}

func parseGfriendsTimestamp(query string) int64 {
	if strings.TrimSpace(query) == "" {
		return 0
	}
	vals, err := url.ParseQuery(query)
	if err != nil {
		return 0
	}
	raw := strings.TrimSpace(vals.Get("t"))
	if raw == "" {
		return 0
	}
	n, _ := strconv.ParseInt(raw, 10, 64)
	return n
}

func gfriendsCandidateBetter(a, b gfriendsCandidate) bool {
	if a.isAIFix != b.isAIFix {
		return a.isAIFix
	}
	if a.ts != b.ts {
		return a.ts > b.ts
	}
	if a.company != b.company {
		return a.company < b.company
	}
	return a.filePart < b.filePart
}

func escapePathSegments(p string) string {
	segs := strings.Split(p, "/")
	for i, seg := range segs {
		segs[i] = url.PathEscape(seg)
	}
	return strings.Join(segs, "/")
}

func buildGfriendsImageURL(contentBase string, cand gfriendsCandidate) string {
	u := strings.TrimRight(contentBase, "/") + "/" + url.PathEscape(cand.company) + "/" + escapePathSegments(cand.filePart)
	if cand.hasQuery && cand.query != "" {
		u += "?" + cand.query
	}
	return u
}

// ---- Provider 2: AVBASE -----------------------------------------------------

func (s *Service) resolveAVBASEBaseURL(cfg config.AppConfig) string {
	ep, _ := s.avatarConfigSnapshot()
	if base := strings.TrimRight(strings.TrimSpace(ep.AVBASEBaseURL), "/"); base != "" {
		return base
	}
	if base := scraperProviderBaseURL(cfg, "AVBASE"); base != "" {
		return base
	}
	return defaultAVBASEBaseURL
}

func (s *Service) lookupAVBASEAvatar(ctx context.Context, cfg config.AppConfig, a db.Actor) (string, error) {
	base := s.resolveAVBASEBaseURL(cfg)
	targetNorms, targetCompacts := buildActorMatchSets(a)
	queries := buildActorSearchNames(a)

	var lastErr error
	for _, q := range queries {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		searchURL := base + "/talents?q=" + url.QueryEscape(q)
		body, err := s.fetchBytes(ctx, cfg, searchURL, maxAvatarHTMLBytes, nil)
		if err != nil {
			if errors.Is(err, errAvatarHTTPNotFound) {
				continue
			}
			if isAvatarProviderBlockedErr(err) {
				return "", err
			}
			lastErr = err
			continue
		}
		if matched := parseAVBASETalentAvatar(base, body, targetNorms, targetCompacts); matched != "" {
			return matched, nil
		}
	}
	return "", lastErr
}

func parseAVBASETalentAvatar(base string, body []byte, targetNorms, targetCompacts map[string]struct{}) string {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return ""
	}
	if rawJSON := extractScriptByID(doc, "__NEXT_DATA__"); rawJSON != "" {
		var root map[string]any
		if json.Unmarshal([]byte(rawJSON), &root) == nil {
			if propsRoot, ok := asMap(root["props"]); ok {
				if props, ok := asMap(propsRoot["pageProps"]); ok {
					if matched := findAVBASEAvatarInProps(base, props, targetNorms, targetCompacts); matched != "" {
						return matched
					}
				}
			}
		}
	}

	// HTML fallback: inspect anchors/cards with <img>.
	var found string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != "" || n == nil {
			return
		}
		if n.Type == html.ElementNode && (n.Data == "a" || n.Data == "div" || n.Data == "li") {
			if img := findFirstElement(n, func(c *html.Node) bool { return c.Data == "img" }); img != nil {
				rawSrc := firstNonEmptyActor(htmlAttr(img, "src"), htmlAttr(img, "data-src"))
				abs := absAvatarURL(base, rawSrc)
				if !isPlaceholderAvatarURL(abs) {
					cands := []string{
						htmlAttr(img, "alt"),
						htmlAttr(img, "title"),
						htmlText(n),
					}
					for _, name := range cands {
						if actorNameMatchesSet(name, targetNorms, targetCompacts) {
							found = abs
							return
						}
					}
				}
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	return found
}

func findAVBASEAvatarInProps(base string, props map[string]any, targetNorms, targetCompacts map[string]struct{}) string {
	for _, key := range []string{"talents", "actors", "results", "items", "casts"} {
		arr, ok := props[key].([]any)
		if !ok {
			continue
		}
		for _, entry := range arr {
			obj, ok := asMap(entry)
			if !ok {
				continue
			}
			names, imgURL := extractAVBASETalentEntry(base, obj)
			if imgURL == "" {
				continue
			}
			for _, name := range names {
				if actorNameMatchesSet(name, targetNorms, targetCompacts) {
					return imgURL
				}
			}
		}
	}
	if talentObj, ok := asMap(props["talent"]); ok {
		names, imgURL := extractAVBASETalentEntry(base, talentObj)
		if imgURL != "" {
			for _, name := range names {
				if actorNameMatchesSet(name, targetNorms, targetCompacts) {
					return imgURL
				}
			}
		}
	}
	return ""
}

func extractAVBASETalentEntry(base string, obj map[string]any) ([]string, string) {
	var names []string
	addName := func(v string) {
		if s := strings.TrimSpace(v); s != "" {
			names = append(names, s)
		}
	}
	addName(jsonStr(obj, "name", "title"))

	var rawImg string
	pickImg := func(m map[string]any) {
		if rawImg != "" || m == nil {
			return
		}
		u := absAvatarURL(base, jsonStr(m, "image_url", "thumb", "avatar_url", "image"))
		if !isPlaceholderAvatarURL(u) {
			rawImg = u
		}
	}
	pickImg(obj)

	if primary, ok := asMap(obj["primary"]); ok {
		addName(jsonStr(primary, "name", "title"))
		pickImg(primary)
	}
	if actorObj, ok := asMap(obj["actor"]); ok {
		addName(jsonStr(actorObj, "name", "title"))
		pickImg(actorObj)
	}
	for _, arrKey := range []string{"aliases", "other_names", "names", "actors"} {
		arr, ok := obj[arrKey].([]any)
		if !ok {
			continue
		}
		for _, elem := range arr {
			switch x := elem.(type) {
			case string:
				addName(x)
			case map[string]any:
				addName(jsonStr(x, "name", "title"))
				pickImg(x)
			}
		}
	}
	return names, rawImg
}

// ---- Provider 3: JAVBUS -----------------------------------------------------

func (s *Service) resolveJAVBUSBaseURL(cfg config.AppConfig) string {
	ep, _ := s.avatarConfigSnapshot()
	if base := strings.TrimRight(strings.TrimSpace(ep.JAVBUSBaseURL), "/"); base != "" {
		return base
	}
	if base := scraperProviderBaseURL(cfg, "JAVBUS"); base != "" {
		return base
	}
	return defaultJAVBUSBaseURL
}

func (s *Service) javbusHeaders(cfg config.AppConfig) map[string]string {
	rawCookie := ""
	for k, v := range cfg.Scraper.Providers {
		if strings.EqualFold(strings.TrimSpace(k), "JAVBUS") {
			rawCookie = strings.TrimSpace(v.Cookie)
			break
		}
	}
	parts := make([]string, 0, 4)
	seen := make(map[string]bool)
	for _, seg := range strings.Split(rawCookie, ";") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		parts = append(parts, seg)
		if k, _, ok := strings.Cut(seg, "="); ok {
			seen[strings.ToLower(strings.TrimSpace(k))] = true
		}
	}
	for _, def := range []struct{ key, pair string }{
		{"existmag", "existmag=all"},
		{"age", "age=verified"},
		{"dv", "dv=1"},
	} {
		if !seen[def.key] {
			parts = append(parts, def.pair)
		}
	}
	return map[string]string{"Cookie": strings.Join(parts, "; ")}
}

func (s *Service) lookupJAVBUSAvatar(ctx context.Context, cfg config.AppConfig, a db.Actor) (string, error) {
	base := s.resolveJAVBUSBaseURL(cfg)
	headers := s.javbusHeaders(cfg)
	targetNorms, targetCompacts := buildActorMatchSets(a)
	queries := buildActorSearchNames(a)

	var lastErr error
	for _, q := range queries {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		searchURL := base + "/searchstar/" + url.PathEscape(q)
		body, err := s.fetchBytes(ctx, cfg, searchURL, maxAvatarHTMLBytes, headers)
		if err != nil {
			if errors.Is(err, errAvatarHTTPNotFound) {
				continue
			}
			if isAvatarProviderBlockedErr(err) {
				return "", err
			}
			lastErr = err
			continue
		}
		if matched := parseJAVBUSAvatarBoxes(base, body, targetNorms, targetCompacts); matched != "" {
			return matched, nil
		}
	}
	return "", lastErr
}

func parseJAVBUSAvatarBoxes(base string, body []byte, targetNorms, targetCompacts map[string]struct{}) string {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return ""
	}
	boxes := findAllElements(doc, func(n *html.Node) bool { return htmlHasClass(n, "avatar-box") })
	for _, box := range boxes {
		img := findFirstElement(box, func(n *html.Node) bool { return n.Data == "img" })
		if img == nil {
			continue
		}
		span := findFirstElement(box, func(n *html.Node) bool { return n.Data == "span" })
		cands := []string{
			htmlAttr(img, "title"),
			htmlAttr(img, "alt"),
			htmlTextExcludingButtons(span),
			htmlTextExcludingButtons(box),
		}
		matched := false
		for _, cand := range cands {
			if strings.TrimSpace(cand) != "" && actorNameMatchesSet(cand, targetNorms, targetCompacts) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		abs := absAvatarURL(base, firstNonEmptyActor(htmlAttr(img, "src"), htmlAttr(img, "data-src")))
		if !isPlaceholderAvatarURL(abs) {
			return abs
		}
	}
	return ""
}

// ---- HTTP client, SSRF guard & image validation -----------------------------

type avatarHTTPError struct {
	StatusCode int
	Host       string
}

func (e *avatarHTTPError) Error() string {
	return fmt.Sprintf("http %d from %s", e.StatusCode, e.Host)
}

func isRetryableAvatarHTTPStatus(code int) bool {
	return code == http.StatusTooManyRequests ||
		code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout
}

func isAvatarProviderBlockedErr(err error) bool {
	var httpErr *avatarHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.StatusCode == http.StatusForbidden || httpErr.StatusCode == http.StatusTooManyRequests
	}
	return false
}

var (
	errAvatarHTTPNotFound = errors.New("http 404 not found")
	avatarBlockedPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
	}
)

func isBlockedAvatarAddr(a netip.Addr, allowLoopback bool) bool {
	if !a.IsValid() || a.Zone() != "" {
		return true
	}
	a = a.Unmap()
	if netguard.IsCloudMetadataIP(a) {
		return true
	}
	if allowLoopback && a.IsLoopback() {
		return false
	}
	if a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsUnspecified() || a.IsMulticast() {
		return true
	}
	for _, p := range avatarBlockedPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func isLocalAvatarHost(lh string) bool {
	lh = strings.ToLower(strings.TrimSuffix(lh, "."))
	if lh == "" || !strings.Contains(lh, ".") {
		return true
	}
	return lh == "localhost" || strings.HasSuffix(lh, ".localhost") ||
		strings.HasSuffix(lh, ".local") || strings.HasSuffix(lh, ".internal") ||
		strings.HasSuffix(lh, ".localdomain") || strings.HasSuffix(lh, ".lan") ||
		strings.HasSuffix(lh, ".home.arpa")
}

func checkAvatarTargetURL(ctx context.Context, u *url.URL, allowLoopback, hasProxy bool) error {
	if u == nil {
		return errors.New("empty url")
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	if u.User != nil {
		return errors.New("userinfo in url is not allowed")
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" {
		return errors.New("empty host")
	}
	if netguard.IsCloudMetadataHost(host) {
		return fmt.Errorf("ssrf: cloud metadata host %q is blocked", host)
	}
	if allowLoopback && (host == "localhost" || host == "127.0.0.1" || host == "::1") {
		return nil
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if isBlockedAvatarAddr(a, allowLoopback) {
			return fmt.Errorf("ssrf: address %s is blocked", host)
		}
		return nil
	}
	if isLocalAvatarHost(host) {
		return fmt.Errorf("ssrf: host %q is not allowed", host)
	}
	if hasProxy {
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return fmt.Errorf("ssrf: dns lookup failed for %s: %w", host, err)
		}
		if len(ips) == 0 {
			return fmt.Errorf("ssrf: %s resolved to no address", host)
		}
		for _, ia := range ips {
			addr, ok := netip.AddrFromSlice(ia.IP)
			if !ok || isBlockedAvatarAddr(addr, allowLoopback) {
				return fmt.Errorf("ssrf: %s resolves to blocked address %s", host, ia.IP)
			}
		}
	}
	return nil
}

func safeAvatarDialContext(allowLoopback bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	nd := &net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		cleanHost := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
		if netguard.IsCloudMetadataHost(cleanHost) {
			return nil, fmt.Errorf("ssrf: cloud metadata host %q is blocked", cleanHost)
		}
		if allowLoopback && (cleanHost == "localhost" || cleanHost == "127.0.0.1" || cleanHost == "::1") {
			return nd.DialContext(ctx, network, addr)
		}
		if a, perr := netip.ParseAddr(cleanHost); perr == nil {
			if isBlockedAvatarAddr(a, allowLoopback) {
				return nil, fmt.Errorf("ssrf: address %s is blocked", cleanHost)
			}
			return nd.DialContext(ctx, network, net.JoinHostPort(a.Unmap().String(), port))
		}
		if isLocalAvatarHost(cleanHost) {
			return nil, fmt.Errorf("ssrf: host %q is not allowed", cleanHost)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, cleanHost)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no addresses for %s", cleanHost)
		}
		for _, ia := range ips {
			a, ok := netip.AddrFromSlice(ia.IP)
			if !ok || isBlockedAvatarAddr(a, allowLoopback) {
				return nil, fmt.Errorf("ssrf: %s resolves to blocked address %s", cleanHost, ia.IP)
			}
		}
		var lastErr error
		for _, ia := range ips {
			c, derr := nd.DialContext(ctx, network, net.JoinHostPort(ia.IP.String(), port))
			if derr == nil {
				return c, nil
			}
			lastErr = derr
		}
		return nil, lastErr
	}
}

func (s *Service) buildAvatarHTTPClient(cfg config.AppConfig) (*http.Client, bool, bool, error) {
	ep, customClient := s.avatarConfigSnapshot()
	allowLoopback := ep.AllowLoopback
	if customClient != nil {
		cp := *customClient
		cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxAvatarRedirects {
				return fmt.Errorf("stopped after %d redirects", maxAvatarRedirects)
			}
			return checkAvatarTargetURL(req.Context(), req.URL, true, false)
		}
		return &cp, true, false, nil
	}

	proxyRaw := strings.TrimSpace(cfg.Scraper.ProxyURL)
	hasProxy := proxyRaw != ""
	poolKey := fmt.Sprintf("%v|%s", allowLoopback, proxyRaw)

	s.avatarPoolMu.Lock()
	if s.avatarPool != nil {
		if pooled, ok := s.avatarPool[poolKey]; ok && pooled != nil {
			s.avatarPoolMu.Unlock()
			return pooled, allowLoopback, hasProxy, nil
		}
	}
	s.avatarPoolMu.Unlock()

	tr := &http.Transport{
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       90 * time.Second,
	}
	if hasProxy {
		pu, err := url.Parse(proxyRaw)
		if err != nil || pu.Hostname() == "" {
			return nil, allowLoopback, false, fmt.Errorf("invalid proxy url: %w", err)
		}
		switch strings.ToLower(pu.Scheme) {
		case "http", "https", "socks5", "socks5h":
		default:
			return nil, allowLoopback, false, fmt.Errorf("unsupported proxy scheme %q", pu.Scheme)
		}
		tr.Proxy = http.ProxyURL(pu)
		tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	} else {
		tr.Proxy = nil
		tr.DialContext = safeAvatarDialContext(allowLoopback)
	}

	var rt http.RoundTripper = tr
	if hasProxy {
		rt = netguard.WrapProxyMetadataGuard(tr)
	}
	cli := &http.Client{
		Transport: rt,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxAvatarRedirects {
				return fmt.Errorf("stopped after %d redirects", maxAvatarRedirects)
			}
			return checkAvatarTargetURL(req.Context(), req.URL, allowLoopback, hasProxy)
		},
	}

	s.avatarPoolMu.Lock()
	if s.avatarPool == nil {
		s.avatarPool = make(map[string]*http.Client)
	}
	if existing, ok := s.avatarPool[poolKey]; ok && existing != nil {
		s.avatarPoolMu.Unlock()
		return existing, allowLoopback, hasProxy, nil
	}
	s.avatarPool[poolKey] = cli
	s.avatarPoolMu.Unlock()

	return cli, allowLoopback, hasProxy, nil
}

func (s *Service) fetchBytes(
	ctx context.Context,
	cfg config.AppConfig,
	rawURL string,
	maxBytes int64,
	extraHeaders map[string]string,
) ([]byte, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, err
	}
	cli, allowLoopback, hasProxy, err := s.buildAvatarHTTPClient(cfg)
	if err != nil {
		return nil, err
	}
	if err := checkAvatarTargetURL(ctx, u, allowLoopback, hasProxy); err != nil {
		return nil, err
	}
	ua := strings.TrimSpace(cfg.Scraper.UserAgent)
	if ua == "" {
		ua = avatarBrowserUA
	}
	ref := avatarRefererForURL(u)

	maxAttempts := len(avatarRetryDelays) + 1
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			delay := avatarRetryDelays[attempt-1]
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", ua)
		if ref != "" {
			req.Header.Set("Referer", ref)
		}
		for k, v := range extraHeaders {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				req.Header.Set(k, v)
			}
		}

		resp, err := cli.Do(req)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode == http.StatusNotFound {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			return nil, errAvatarHTTPNotFound
		}
		if resp.StatusCode != http.StatusOK {
			code := resp.StatusCode
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if isRetryableAvatarHTTPStatus(code) && attempt < maxAttempts-1 {
				continue
			}
			return nil, &avatarHTTPError{StatusCode: code, Host: u.Host}
		}
		if resp.ContentLength > maxBytes {
			resp.Body.Close()
			return nil, fmt.Errorf("response too large: %d > %d bytes", resp.ContentLength, maxBytes)
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		resp.Body.Close()
		if rerr != nil {
			return nil, rerr
		}
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("response exceeds %d bytes", maxBytes)
		}
		return data, nil
	}
	return nil, errors.New("avatar fetch exhausted retries")
}

func (s *Service) downloadAvatarImage(ctx context.Context, cfg config.AppConfig, rawURL string) ([]byte, error) {
	data, err := s.fetchBytes(ctx, cfg, rawURL, maxActorAvatarBytes, map[string]string{
		"Accept": "image/avif,image/webp,image/apng,image/*,*/*;q=0.8",
	})
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, ErrUnsupportedAvatarType
	}
	if _, ok := safeAvatarMIME(data); !ok {
		return nil, ErrUnsupportedAvatarType
	}
	return data, nil
}

func safeAvatarMIME(data []byte) (string, bool) {
	if len(data) == 0 {
		return "", false
	}
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	ct := strings.ToLower(strings.TrimSpace(http.DetectContentType(head)))
	switch ct {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		return ct, true
	default:
		return "", false
	}
}

func avatarRefererForURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case strings.Contains(host, "javbus"):
		return "https://www.javbus.com/"
	case strings.Contains(host, "avbase"):
		return "https://www.avbase.net/"
	case strings.Contains(host, "dmm.co.jp"), strings.Contains(host, "dmm.com"):
		return "https://www.dmm.co.jp/"
	case strings.Contains(host, "jdbstatic"), strings.Contains(host, "javdb"):
		return "https://javdb.com/"
	default:
		return ""
	}
}

// ---- Helpers ----------------------------------------------------------------

func scraperProviderBaseURL(cfg config.AppConfig, provider string) string {
	for k, v := range cfg.Scraper.Providers {
		if strings.EqualFold(strings.TrimSpace(k), provider) {
			if base := strings.TrimRight(strings.TrimSpace(v.BaseURL), "/"); base != "" {
				return base
			}
		}
	}
	return ""
}

func buildActorMatchSets(a db.Actor) (norms, compacts map[string]struct{}) {
	norms = make(map[string]struct{}, 1+len(a.Aliases))
	compacts = make(map[string]struct{}, 1+len(a.Aliases))
	add := func(raw string) {
		if nk := db.NormalizeActorName(raw); nk != "" {
			norms[nk] = struct{}{}
		}
		if ck := compactActorKey(raw); ck != "" {
			compacts[ck] = struct{}{}
		}
	}
	add(a.Name)
	for _, al := range a.Aliases {
		add(al)
	}
	return norms, compacts
}

func buildActorSearchNames(a db.Actor) []string {
	out := make([]string, 0, 1+len(a.Aliases))
	seen := make(map[string]struct{}, 1+len(a.Aliases))
	add := func(raw string) {
		s := strings.TrimSpace(raw)
		nk := db.NormalizeActorName(s)
		if nk == "" {
			return
		}
		if _, dup := seen[nk]; dup {
			return
		}
		seen[nk] = struct{}{}
		out = append(out, s)
	}
	add(a.Name)
	for _, al := range a.Aliases {
		add(al)
	}
	return out
}

func actorNameMatchesSet(raw string, norms, compacts map[string]struct{}) bool {
	if nk := db.NormalizeActorName(raw); nk != "" {
		if _, ok := norms[nk]; ok {
			return true
		}
	}
	if ck := compactActorKey(raw); ck != "" {
		if _, ok := compacts[ck]; ok {
			return true
		}
	}
	return false
}

func absAvatarURL(base, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if strings.HasPrefix(ref, "//") {
		scheme := "https:"
		if strings.HasPrefix(strings.ToLower(base), "http://") {
			scheme = "http:"
		}
		return scheme + ref
	}
	b, err := url.Parse(base)
	if err != nil {
		return ref
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

func asMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok && m != nil
}

func jsonStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func htmlAttr(n *html.Node, key string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.Attr {
		if a.Key == key {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

func htmlHasClass(n *html.Node, class string) bool {
	if n == nil {
		return false
	}
	for _, c := range strings.Fields(htmlAttr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

func htmlText(n *html.Node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(c *html.Node) {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
			b.WriteByte(' ')
		}
		if c.Type == html.ElementNode && (c.Data == "script" || c.Data == "style") {
			return
		}
		for ch := c.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

func htmlTextExcludingButtons(n *html.Node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(c *html.Node) {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
			b.WriteByte(' ')
		}
		if c.Type == html.ElementNode && (c.Data == "script" || c.Data == "style" || c.Data == "button") {
			return
		}
		for ch := c.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

func findFirstElement(n *html.Node, match func(*html.Node) bool) *html.Node {
	if n == nil {
		return nil
	}
	var res *html.Node
	var walk func(*html.Node) bool
	walk = func(c *html.Node) bool {
		if c.Type == html.ElementNode && match(c) {
			res = c
			return true
		}
		for ch := c.FirstChild; ch != nil; ch = ch.NextSibling {
			if walk(ch) {
				return true
			}
		}
		return false
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if walk(ch) {
			break
		}
	}
	return res
}

func findAllElements(n *html.Node, match func(*html.Node) bool) []*html.Node {
	if n == nil {
		return nil
	}
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(c *html.Node) {
		if c.Type == html.ElementNode && match(c) {
			out = append(out, c)
		}
		for ch := c.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		walk(ch)
	}
	return out
}

func extractScriptByID(doc *html.Node, id string) string {
	node := findFirstElement(doc, func(n *html.Node) bool {
		return n.Data == "script" && htmlAttr(n, "id") == id
	})
	if node == nil || node.FirstChild == nil {
		return ""
	}
	return node.FirstChild.Data
}
