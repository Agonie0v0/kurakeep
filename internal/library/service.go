// Package library implements the media library management service:
// library roots, incremental scanning, item metadata / NFO editing, in-place rescrape,
// reorganize, media probing, artwork and subtitle actions, asset backfill jobs and
// playback stream resolution.
//
// Safety rules enforced throughout the package:
//   - Removing a root (or an item) from the index never touches files unless deletion is
//     explicitly requested AND confirmed.
//   - A scan that cannot reach its root (offline mount, network error, revoked cookie)
//     never wipes or marks the existing index; it only flags the root offline.
//   - Every write into a media directory goes through storage.FileReplaceClient (backup,
//     upload, verify, restore on failure) honoring the configured OverwritePolicy.
package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

var (
	// ErrNotFound is returned when a root, item, file or job does not exist.
	ErrNotFound = errors.New("library: not found")
	// ErrConfirmRequired is returned when a destructive action lacks an explicit confirmation.
	ErrConfirmRequired = errors.New("library: destructive action requires explicit confirmation")
	// ErrInvalidArgument is returned for malformed requests.
	ErrInvalidArgument = errors.New("library: invalid argument")
	// ErrRootOffline is returned when the storage backing a root cannot be reached.
	ErrRootOffline = errors.New("library: root is offline or unreachable")
	// ErrUnsupported is returned when the storage backend lacks a required capability.
	ErrUnsupported = errors.New("library: operation not supported by storage backend")
	// ErrBusy is returned when a conflicting background task is already running.
	ErrBusy = errors.New("library: another task is already running")
	// ErrConfirmStale is returned when destructive root removal confirmation metadata does not match live state.
	ErrConfirmStale = errors.New("library: delete confirmation is stale or mismatched")
	// ErrStorageMismatch is returned when an item, root, and active storage client belong to different storage instances.
	ErrStorageMismatch = fmt.Errorf("%w: 存储实例不匹配", ErrIdentityConflict)
	// ErrOpsBudgetExceeded is returned when an operation requires more storage ops than MaxOpsPerRun allows.
	ErrOpsBudgetExceeded = errors.New("library: operation count exceeds max_ops_per_run budget")
)

// ImageFetcher downloads and decodes a remote image (artwork.Downloader satisfies it).
type ImageFetcher interface {
	DownloadImage(ctx context.Context, rawURL string) (image.Image, []byte, error)
}

// TrailerFetcher downloads a trailer video (artwork.Downloader satisfies it).
type TrailerFetcher interface {
	DownloadTrailer(ctx context.Context, rawURL string, maxBytes int64) ([]byte, string, error)
}

// Prober probes media streams (cover.Service / cover.Capturer satisfy it).
type Prober interface {
	ProbeMediaInfo(ctx context.Context, src *storage.DownloadSource) (*cover.MediaProbeInfo, error)
}

// Options configures optional collaborators. Zero values get production defaults.
type Options struct {
	// DataDir is the KuraKeep data directory (artwork cache lives in DataDir/covers).
	DataDir string
	// LoadConfig loads the current AppConfig (default: db.LoadConfig).
	LoadConfig func(ctx context.Context) (config.AppConfig, error)
	// ScraperFactory builds the multi-source scraper (default: NewScraperEngine backed by scrape_cache).
	ScraperFactory func(cfg config.AppConfig) (*scraper.Engine, error)
	// Images downloads artwork (default: artwork.NewDownloader with SSRF protection).
	Images ImageFetcher
	// Trailers downloads trailers (default: artwork.NewDownloader).
	Trailers TrailerFetcher
	// Prober probes media info (default: the cover.Service passed to New).
	Prober Prober
	// SubtitleRegistry builds the online subtitle registry (default: from cfg.Subtitle).
	SubtitleRegistry func(cfg config.AppConfig) *subtitle.Registry
	// ActorAvatarHook ensures scraped actors have cached avatars and returns normalized-name -> avatar_url mappings.
	ActorAvatarHook func(ctx context.Context, names []string, hints map[string]string) map[string]string
	// FFmpegPath is used by the playback command builder (default "ffmpeg").
	FFmpegPath string
	// WatchTickInterval overrides how often StartScheduler polls library_roots (default 10s).
	WatchTickInterval time.Duration
	// Now overrides the clock (tests).
	Now func() time.Time
}

// Service is the media library service. It is safe for concurrent use.
type Service struct {
	db             *db.DB
	cover          *cover.Service
	storageFactory func(config.AppConfig) (storage.Client, error)
	opts           Options
	customImages    bool
	customTrailers  bool
	actorHookMu     sync.RWMutex
	actorAvatarHook func(ctx context.Context, names []string, hints map[string]string) map[string]string

	scanMu   sync.Mutex
	scanning map[int64]context.CancelFunc // nil reserves a root for deletion or reorganization

	backfillMu   sync.Mutex
	backfill     BackfillProgress
	backfillStop context.CancelFunc
	repairMu     sync.Mutex

	schedMu          sync.Mutex
	schedCancel      context.CancelFunc
	schedWG          sync.WaitGroup
	schedLastAttempt map[int64]int64
	schedRootLocks   map[int64]*sync.Mutex
}

// New constructs the library service.
func New(d *db.DB, coverSvc *cover.Service, storageFactory func(config.AppConfig) (storage.Client, error), opts Options) *Service {
	if storageFactory == nil {
		storageFactory = storage.NewClientFromConfig
	}
	if opts.LoadConfig == nil && d != nil {
		opts.LoadConfig = d.LoadConfig
	}
	if opts.ScraperFactory == nil {
		opts.ScraperFactory = func(cfg config.AppConfig) (*scraper.Engine, error) { return NewScraperEngine(cfg, d) }
	}
	customImages := opts.Images != nil
	customTrailers := opts.Trailers != nil
	if opts.Images == nil || opts.Trailers == nil {
		dl := artwork.NewDownloader()
		if opts.Images == nil {
			opts.Images = dl
		}
		if opts.Trailers == nil {
			opts.Trailers = dl
		}
	}
	if opts.Prober == nil && coverSvc != nil {
		opts.Prober = coverSvc
	}
	if opts.SubtitleRegistry == nil {
		opts.SubtitleRegistry = DefaultSubtitleRegistry
	}
	if strings.TrimSpace(opts.FFmpegPath) == "" {
		opts.FFmpegPath = "ffmpeg"
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Service{
		db:               d,
		cover:            coverSvc,
		storageFactory:   storageFactory,
		opts:             opts,
		customImages:     customImages,
		customTrailers:   customTrailers,
		actorAvatarHook:  opts.ActorAvatarHook,
		scanning:         map[int64]context.CancelFunc{},
		schedLastAttempt: map[int64]int64{},
		schedRootLocks:   map[int64]*sync.Mutex{},
	}
}

func (s *Service) effectiveImageFetcher(cfg config.AppConfig) ImageFetcher {
	if s.customImages && s.opts.Images != nil {
		return s.opts.Images
	}
	return artwork.SharedDownloaderForProxy(cfg.Scraper.ProxyURL)
}

func (s *Service) effectiveTrailerFetcher(cfg config.AppConfig) TrailerFetcher {
	if s.customTrailers && s.opts.Trailers != nil {
		return s.opts.Trailers
	}
	return artwork.SharedDownloaderForProxy(cfg.Scraper.ProxyURL)
}

func (s *Service) effectiveArtworkDownloader(cfg config.AppConfig) *artwork.Downloader {
	if s.customImages {
		if dl, ok := s.opts.Images.(*artwork.Downloader); ok && dl != nil {
			return dl
		}
		return nil
	}
	return artwork.SharedDownloaderForProxy(cfg.Scraper.ProxyURL)
}

// SetActorAvatarHook registers an optional callback that ensures scraped actors have cached avatars
// and returns normalized-name -> avatar_url mappings for NFO rendering.
func (s *Service) SetActorAvatarHook(fn func(ctx context.Context, names []string, hints map[string]string) map[string]string) {
	if s == nil {
		return
	}
	s.actorHookMu.Lock()
	s.actorAvatarHook = fn
	s.actorHookMu.Unlock()
}

func (s *Service) ensureActorAvatars(ctx context.Context, names []string, hints map[string]string) map[string]string {
	if s == nil || len(names) == 0 {
		return nil
	}
	s.actorHookMu.RLock()
	fn := s.actorAvatarHook
	s.actorHookMu.RUnlock()
	if fn == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	hctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	return fn(hctx, names, hints)
}

func (s *Service) now() time.Time { return s.opts.Now() }

func (s *Service) loadConfig(ctx context.Context) (config.AppConfig, error) {
	if s.opts.LoadConfig == nil {
		return config.DefaultConfig(), nil
	}
	return s.opts.LoadConfig(ctx)
}

// itemContext bundles everything needed to operate on one media item's directory.
type itemContext struct {
	cfg    config.AppConfig
	item   *db.MediaItem
	root   *db.LibraryRoot // nil for detached / legacy items
	client storage.Client
	relDir string // directory relative to the root (used for local_strm / metadata_dir delivery)
}

func closeStorageClient(c storage.Client) {
	if cl, ok := c.(io.Closer); ok && cl != nil {
		_ = cl.Close()
	}
}

func (ic *itemContext) close() {
	if ic == nil {
		return
	}
	closeStorageClient(ic.client)
	ic.client = nil
}

func (s *Service) getItem(ctx context.Context, id int64) (*db.MediaItem, error) {
	if id <= 0 {
		return nil, fmt.Errorf("%w: item id", ErrInvalidArgument)
	}
	it, err := s.db.GetMediaItem(ctx, id)
	if err != nil {
		if isNoRows(err) {
			return nil, fmt.Errorf("%w: media item %d", ErrNotFound, id)
		}
		return nil, err
	}
	return it, nil
}

func (s *Service) getRoot(ctx context.Context, id int64) (*db.LibraryRoot, error) {
	if id <= 0 {
		return nil, fmt.Errorf("%w: root id", ErrInvalidArgument)
	}
	r, err := s.db.GetLibraryRoot(ctx, id)
	if err != nil {
		if isNoRows(err) {
			return nil, fmt.Errorf("%w: library root %d", ErrNotFound, id)
		}
		return nil, err
	}
	return r, nil
}

func rootStorageConfig(c config.AppConfig, root *db.LibraryRoot) (config.AppConfig, string) {
	ref := ""
	if root != nil {
		c.Backend = root.Backend
		ref = root.RootPath
		if strings.EqualFold(root.Backend, config.BackendLocal) {
			if strings.TrimSpace(c.LocalRoot) == "" || isStandaloneLocalRootPath(c.LocalRoot, root.RootPath) {
				c.LocalRoot = root.RootPath
				ref = "/"
			}
		}
	}
	return c, ref
}

// clientForRoot returns the client and the storage reference of the root directory.
func (s *Service) clientForRoot(cfg config.AppConfig, root *db.LibraryRoot) (storage.Client, string, error) {
	c, ref := rootStorageConfig(cfg, root)
	client, err := s.storageFactory(c)
	if err != nil {
		return nil, "", err
	}
	if client == nil {
		return nil, "", fmt.Errorf("%w: storage client is nil", ErrRootOffline)
	}
	return client, ref, nil
}

func isSameOrSubPath(candidate, parent string) bool {
	c, p := cleanSlash(candidate), cleanSlash(parent)
	if runtime.GOOS == "windows" {
		c, p = strings.ToLower(c), strings.ToLower(p)
	}
	if c == "" || p == "" {
		return false
	}
	if p == "/" {
		return strings.HasPrefix(c, "/")
	}
	return c == p || strings.HasPrefix(c, p+"/")
}

func isStandaloneLocalRootPath(localRoot, rootPath string) bool {
	rp := strings.TrimSpace(rootPath)
	lr := strings.TrimSpace(localRoot)
	if rp == "" || lr == "" {
		return false
	}
	if isSameOrSubPath(rp, lr) {
		return false
	}
	if filepath.VolumeName(rp) != "" {
		return true
	}
	if !filepath.IsAbs(rp) {
		return false
	}
	// On POSIX, "/Movies" is syntactically absolute; treat it as standalone only when it exists on host OS
	// and is NOT a virtual subpath inside localRoot.
	virtualCandidate := filepath.Join(lr, filepath.FromSlash(strings.TrimPrefix(cleanSlash(rp), "/")))
	if st, err := os.Stat(virtualCandidate); err == nil && st.IsDir() {
		return false
	}
	if st, err := os.Stat(rp); err == nil && st.IsDir() {
		return true
	}
	return false
}

func (s *Service) storageScopeForRoot(cfg config.AppConfig, root *db.LibraryRoot, client storage.Client) string {
	c, _ := rootStorageConfig(cfg, root)
	if client == nil && c.Backend == config.BackendLocal && c.LocalRoot != "" {
		if lc, err := storage.NewLocalClient(c.LocalRoot); err == nil {
			client = lc
		}
	}
	return db.NormalizeStorageScope(storage.InstanceID(c, client))
}

func (s *Service) itemCtx(ctx context.Context, id int64) (*itemContext, error) {
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return nil, err
	}
	it, err := s.getItem(ctx, id)
	if err != nil {
		return nil, err
	}
	ic := &itemContext{cfg: cfg, item: it}
	if it.RootID > 0 {
		r, rerr := s.db.GetLibraryRoot(ctx, it.RootID)
		if rerr != nil {
			if isNoRows(rerr) {
				return nil, fmt.Errorf("%w: 所属媒体库 %d 不存在或已移除", ErrStorageMismatch, it.RootID)
			}
			return nil, rerr
		}
		ic.root = r
	}
	client, _, err := s.clientForRoot(cfg, ic.root)
	if err != nil {
		return nil, err
	}
	clientScope := s.storageScopeForRoot(cfg, ic.root, client)
	itemScope := db.NormalizeStorageScope(it.StorageScope)
	if clientScope == "" {
		closeStorageClient(client)
		return nil, fmt.Errorf("%w: 无法确认当前存储实例", ErrStorageMismatch)
	}
	if itemScope == "" {
		closeStorageClient(client)
		return nil, fmt.Errorf("%w: 作品 %d 缺少存储实例标识，请先核对并扫描媒体库", ErrStorageMismatch, it.ID)
	}
	if itemScope != clientScope {
		closeStorageClient(client)
		return nil, fmt.Errorf("%w: 作品存储实例 (%s) 与当前存储 (%s) 不一致", ErrStorageMismatch, itemScope, clientScope)
	}
	if ic.root != nil {
		rootScope := db.NormalizeStorageScope(ic.root.StorageScope)
		if rootScope == "" || rootScope != clientScope || rootScope != itemScope {
			closeStorageClient(client)
			return nil, fmt.Errorf("%w: 媒体库存储实例 (%s) 与当前存储/作品 (%s) 不一致", ErrStorageMismatch, rootScope, clientScope)
		}
	}
	ic.client = client
	ic.relDir = relativeDirForItem(cfg, ic.root, it.CategoryID, it.TargetDir)
	return ic, nil
}

func matchRelativeSubPath(target, base string) (string, bool) {
	t := cleanSlash(target)
	b := cleanSlash(base)
	if t == "" || b == "" || b == "/" {
		return "", false
	}
	tVol := filepath.VolumeName(t)
	bVol := filepath.VolumeName(b)
	if (tVol == "") != (bVol == "") {
		return "", false
	}
	if tVol == "" {
		if !strings.HasPrefix(t, "/") {
			t = "/" + t
		}
		if !strings.HasPrefix(b, "/") {
			b = "/" + b
		}
	}
	tParts := strings.Split(strings.Trim(t, "/"), "/")
	bParts := strings.Split(strings.Trim(b, "/"), "/")
	if len(bParts) == 0 || len(tParts) <= len(bParts) {
		return "", false
	}
	for i := range bParts {
		if !strings.EqualFold(tParts[i], bParts[i]) {
			return "", false
		}
	}
	rel := strings.Join(tParts[len(bParts):], "/")
	if rel == "" {
		return "", false
	}
	return rel, true
}

func matchCategoryLibraryRelDir(cfg config.AppConfig, categoryID, target string) (string, bool) {
	if libDir := strings.TrimSpace(cfg.CategoryLibraryDir(categoryID)); libDir != "" {
		if rel, ok := matchRelativeSubPath(target, libDir); ok {
			return rel, true
		}
	}
	var (
		bestPrefixLen int
		bestRel       string
		found         bool
	)
	for _, cat := range cfg.Categories {
		libDir := strings.TrimSpace(cat.LibraryDir)
		if libDir == "" {
			continue
		}
		if rel, ok := matchRelativeSubPath(target, libDir); ok {
			normLib := cleanSlash(libDir)
			if filepath.VolumeName(normLib) == "" && !strings.HasPrefix(normLib, "/") {
				normLib = "/" + normLib
			}
			if !found || len(normLib) > bestPrefixLen {
				bestPrefixLen = len(normLib)
				bestRel = rel
				found = true
			}
		}
	}
	return bestRel, found
}

// relativeDirForItem returns target relative to the item's category library directory
// (falling back to longest configured category library dir, then root.RootPath, then leaf name).
func relativeDirForItem(cfg config.AppConfig, root *db.LibraryRoot, categoryID, target string) string {
	if rel, ok := matchCategoryLibraryRelDir(cfg, categoryID, target); ok {
		return rel
	}
	return relativeDir(root, target)
}

// relativeDir returns target relative to the root path (or the leaf name when unrelated).
func relativeDir(root *db.LibraryRoot, target string) string {
	if root != nil {
		if rel, ok := matchRelativeSubPath(target, root.RootPath); ok {
			return rel
		}
	}
	t := cleanSlash(target)
	if t == "" || t == "/" {
		return ""
	}
	return path.Base(t)
}

func cleanSlash(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	if s == "" {
		return ""
	}
	c := path.Clean(s)
	if c == "." {
		return ""
	}
	return c
}

func joinSlash(base, name string) string {
	b := strings.TrimRight(cleanSlash(base), "/")
	n := strings.Trim(strings.ReplaceAll(name, `\`, "/"), "/")
	if n == "" {
		if b == "" {
			return "/"
		}
		return b
	}
	if b == "" {
		return "/" + n
	}
	return b + "/" + n
}

func isNoRows(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}

func isFatal(err error) bool {
	if err == nil {
		return false
	}
	var stop *storage.StopRunError
	return errors.As(err, &stop) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[strings.ToLower(v)] {
			continue
		}
		seen[strings.ToLower(v)] = true
		out = append(out, v)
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
