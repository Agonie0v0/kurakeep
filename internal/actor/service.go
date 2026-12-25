package actor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

const (
	actorExtraKVPrefix = "actor_extra:"
	mediaPageSize      = 500
)

var (
	// ErrDBNotInitialized is returned when Service was constructed with a nil *db.DB.
	ErrDBNotInitialized = errors.New("演员服务数据库未初始化")
	// ErrInvalidActorID is returned when an actor ID is non-positive.
	ErrInvalidActorID = errors.New("演员 ID 无效")
	// ErrActorNameEmpty is returned when UpsertActor receives an empty actor name.
	ErrActorNameEmpty = errors.New("演员名称不能为空")
)

// EmbyClient abstracts the Emby REST operations used by the actor service.
type EmbyClient interface {
	Configured() bool
	FindPersonByName(ctx context.Context, name string) (*emby.Person, error)
	GetPerson(ctx context.Context, personID string) (emby.Person, error)
	GetItemPeople(ctx context.Context, itemID string) ([]emby.PersonRef, error)
	FetchImageWithWidth(ctx context.Context, itemID, kind string, maxWidth int) ([]byte, string, error)
	UpdatePersonMetadata(ctx context.Context, personID string, upd emby.PersonMetadataUpdate) error
	UploadPersonImage(ctx context.Context, personID, imageType string, data []byte, contentType string) error
}

// Service manages canonical actors, media-actor links, duplicate conflict resolution,
// extra metadata (TMDB ID, photos), and Emby person synchronization.
type Service struct {
	db             *db.DB
	loadConfig     func(context.Context) (config.AppConfig, error)
	embyFactory    func(config.AppConfig) EmbyClient
	storageFactory func(config.AppConfig) (storage.Client, error)
	dataDir        string

	syncMu     sync.Mutex
	syncStatus EmbySyncStatus
	syncCancel context.CancelFunc
	syncDoneCh chan struct{}

	avatarMu     sync.Mutex
	avatarStatus ActorAvatarScrapeStatus
	avatarCancel context.CancelFunc
	avatarDoneCh chan struct{}

	gfriendsMu       sync.Mutex
	gfriendsCache    *gfriendsIndex
	gfriendsFetched  time.Time
	gfriendsSource   string
	gfriendsFailedAt time.Time
	gfriendsFailKey  string
	gfriendsLoading  chan struct{}

	avatarClientMu   sync.RWMutex
	avatarHTTPClient *http.Client
	avatarEndpoints  AvatarScraperEndpoints

	avatarPoolMu sync.Mutex
	avatarPool   map[string]*http.Client

	bgAvatarWG  sync.WaitGroup
	bgAvatarSem chan struct{}
}

// New constructs a Service with explicit dependencies.
func New(
	d *db.DB,
	loadConfig func(context.Context) (config.AppConfig, error),
	embyFactory func(config.AppConfig) EmbyClient,
	dataDir string,
) *Service {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = "./data"
	}
	return &Service{
		db:             d,
		loadConfig:     loadConfig,
		embyFactory:    embyFactory,
		storageFactory: storage.NewClientFromConfig,
		dataDir:        dir,
		syncStatus:     EmbySyncStatus{Errors: []string{}},
		avatarStatus:   ActorAvatarScrapeStatus{Errors: []string{}, Providers: []string{}},
		avatarPool:     make(map[string]*http.Client),
		bgAvatarSem:    make(chan struct{}, 2),
	}
}

// NewDefault constructs a Service backed by d.LoadConfig and emby.NewClient from cfg.Emby.
func NewDefault(d *db.DB, dataDir string) *Service {
	var loadCfg func(context.Context) (config.AppConfig, error)
	if d != nil {
		loadCfg = d.LoadConfig
	}
	return New(d, loadCfg, newEmbyClientFromConfig, dataDir)
}

// SetStorageFactory replaces the storage client factory used by NFO write-backs when fn != nil
// (e.g. to inject a shared rate-limited 115 client factory from the API server).
func (s *Service) SetStorageFactory(fn func(config.AppConfig) (storage.Client, error)) {
	if s == nil || fn == nil {
		return
	}
	s.storageFactory = fn
}

func newEmbyClientFromConfig(cfg config.AppConfig) EmbyClient {
	mappings := make([]emby.PathMapping, 0, len(cfg.Emby.PathMappings))
	for _, m := range cfg.Emby.PathMappings {
		mappings = append(mappings, emby.PathMapping{
			CloudPrefix: m.CloudPrefix,
			EmbyPrefix:  m.EmbyPrefix,
		})
	}
	return emby.NewClient(emby.Options{
		Enabled:      cfg.Emby.Enabled,
		BaseURL:      strings.TrimSpace(cfg.Emby.BaseURL),
		APIKey:       strings.TrimSpace(cfg.Emby.APIKey),
		PathMappings: mappings,
		TimeoutSec:   15,
	})
}

// SyncResult summarizes one SyncFromLibrary pass over media_items.
type SyncResult struct {
	MediaScanned int `json:"media_scanned"`
	MediaUpdated int `json:"media_updated"`
	LinksSynced  int `json:"links_synced"`
	ActorsTotal  int `json:"actors_total"`
}

// ListQuery specifies filtering and pagination for ListActors.
type ListQuery struct {
	Query      string `json:"query"`
	SyncStatus string `json:"sync_status"`
	Limit      int    `json:"limit"`
	Offset     int    `json:"offset"`
}

// ActorInput holds editable fields for creating or updating an actor.
type ActorInput struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Aliases   []string `json:"aliases"`
	AvatarURL string   `json:"avatar_url"`
	Bio       string   `json:"bio"`
	TMDBID    string   `json:"tmdb_id"`
	Photos    []string `json:"photos"`
}

// ActorExtra stores non-schema actor attributes in KV (`actor_extra:<id>`).
type ActorExtra struct {
	TMDBID string   `json:"tmdb_id,omitempty"`
	Photos []string `json:"photos,omitempty"`
}

// ActorView combines a db.Actor record with its KV-backed extra metadata.
type ActorView struct {
	db.Actor
	TMDBID          string   `json:"tmdb_id"`
	Photos          []string `json:"photos"`
	IsMaleCandidate bool     `json:"is_male_candidate,omitempty"`
	NFOSynced       int      `json:"nfo_synced,omitempty"`
	NFOWarnings     []string `json:"nfo_warnings,omitempty"`
}

// BatchDeleteResult summarizes one BatchDeleteActors execution.
type BatchDeleteResult struct {
	Deleted        int      `json:"deleted"`
	AffectedMovies int      `json:"affected_movies"`
	Blacklisted    int      `json:"blacklisted,omitempty"`
	NFOSynced      int      `json:"nfo_synced,omitempty"`
	NFOWarnings    []string `json:"nfo_warnings,omitempty"`
}

// LinkedMovie summarizes one movie associated with an actor.
type LinkedMovie struct {
	ID          int64  `json:"id"`
	Number      string `json:"number"`
	Title       string `json:"title"`
	ReleaseDate string `json:"release_date,omitempty"`
	Year        int    `json:"year,omitempty"`
}

// ActorDetail contains an actor's full view plus its linked movies.
type ActorDetail struct {
	ActorView
	Movies []LinkedMovie `json:"movies"`
}

// MergePreview describes the exact outcome of merging sourceIDs into targetID.
type MergePreview struct {
	TargetID       int64         `json:"target_id"`
	SourceIDs      []int64       `json:"source_ids"`
	TargetName     string        `json:"target_name"`
	MergedAliases  []string      `json:"merged_aliases"`
	AvatarURL      string        `json:"avatar_url"`
	AvatarCache    string        `json:"avatar_cache"`
	Bio            string        `json:"bio"`
	TMDBID         string        `json:"tmdb_id"`
	Photos         []string      `json:"photos"`
	AffectedMovies []LinkedMovie `json:"affected_movies"`
	AffectedCount  int           `json:"affected_count"`
	NFOSynced      int           `json:"nfo_synced,omitempty"`
	NFOWarnings    []string      `json:"nfo_warnings,omitempty"`
}

func (s *Service) ensureDB() error {
	if s == nil || s.db == nil {
		return ErrDBNotInitialized
	}
	return nil
}

func (s *Service) actorBlacklistSet(ctx context.Context) map[string]struct{} {
	if s == nil {
		return nil
	}
	var combined []string
	if s.loadConfig != nil {
		if cfg, err := s.loadConfig(ctx); err == nil && len(cfg.Scraper.ActorBlacklist) > 0 {
			combined = append(combined, cfg.Scraper.ActorBlacklist...)
		}
	}
	if s.db != nil {
		if cfg, err := s.db.LoadConfig(ctx); err == nil && len(cfg.Scraper.ActorBlacklist) > 0 {
			combined = append(combined, cfg.Scraper.ActorBlacklist...)
		}
	}
	return metadata.BuildActorBlacklistSet(combined)
}

// SyncFromLibrary pages all media_items and ensures actors + media_actors links match
// MediaItem.Actors (updating only items with missing links or differing normalized actor names).
func (s *Service) SyncFromLibrary(ctx context.Context) (SyncResult, error) {
	if err := s.ensureDB(); err != nil {
		return SyncResult{}, err
	}

	blacklistSet := s.actorBlacklistSet(ctx)
	var res SyncResult
	page := 1
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		items, total, err := s.db.QueryMediaItems(ctx, db.MediaFilter{
			Page:     page,
			PageSize: mediaPageSize,
		})
		if err != nil {
			return res, err
		}
		if len(items) == 0 {
			break
		}
		for _, m := range items {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			res.MediaScanned++
			filtered := metadata.FilterKnownJAVMaleActors(cleanUniqueActorNames(m.Actors))
			wantNames := filtered
			if len(blacklistSet) > 0 && len(filtered) > 0 {
				wantNames = make([]string, 0, len(filtered))
				for _, name := range filtered {
					if metadata.IsActorBlacklisted(name, blacklistSet) {
						continue
					}
					wantNames = append(wantNames, name)
				}
			}
			links, err := s.db.ListMediaActors(ctx, m.ID)
			if err != nil {
				return res, err
			}
			if !needsMediaActorSync(links, wantNames) {
				continue
			}
			newLinks := make([]db.MediaActorLink, 0, len(wantNames))
			for i, name := range wantNames {
				newLinks = append(newLinks, db.MediaActorLink{
					Name:      name,
					SortOrder: i,
				})
			}
			if err := s.db.SetMediaActors(ctx, m.ID, newLinks); err != nil {
				return res, err
			}
			res.MediaUpdated++
			res.LinksSynced += len(newLinks)
		}
		if (page-1)*mediaPageSize+len(items) >= total || len(items) < mediaPageSize {
			break
		}
		page++
	}

	actors, err := s.db.ListActors(ctx, "", "", 0, 0)
	if err != nil {
		return res, err
	}
	res.ActorsTotal = len(actors)
	return res, nil
}

func needsMediaActorSync(links []db.MediaActorLink, wantNames []string) bool {
	if len(links) == 0 {
		return len(wantNames) > 0
	}
	if len(links) != len(wantNames) {
		return true
	}
	for i := range links {
		if db.NormalizeActorName(links[i].Name) != db.NormalizeActorName(wantNames[i]) {
			return true
		}
	}
	return false
}

// ListActors lists actors matching q along with their KV extras.
func (s *Service) ListActors(ctx context.Context, q ListQuery) ([]ActorView, error) {
	if err := s.ensureDB(); err != nil {
		return nil, err
	}
	actors, err := s.db.ListActors(ctx, q.Query, q.SyncStatus, q.Limit, q.Offset)
	if err != nil {
		return nil, err
	}
	out := make([]ActorView, 0, len(actors))
	for _, a := range actors {
		extra, err := s.getActorExtra(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, buildActorView(a, extra))
	}
	return out, nil
}

// GetActor loads one actor, its KV extras, and all linked movies.
func (s *Service) GetActor(ctx context.Context, id int64) (*ActorDetail, error) {
	if err := s.ensureDB(); err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, ErrInvalidActorID
	}
	a, err := s.db.GetActor(ctx, id)
	if err != nil {
		return nil, err
	}
	extra, err := s.getActorExtra(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	movies, err := s.listMoviesForActor(ctx, *a)
	if err != nil {
		return nil, err
	}
	return &ActorDetail{
		ActorView: buildActorView(*a, extra),
		Movies:    movies,
	}, nil
}

// UpsertActor creates or updates an actor and persists TMDBID/Photos in KV.
func (s *Service) UpsertActor(ctx context.Context, in ActorInput) (*ActorView, error) {
	if err := s.ensureDB(); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, ErrActorNameEmpty
	}

	var existing *db.Actor
	var existingMovies []LinkedMovie
	if in.ID > 0 {
		var err error
		existing, err = s.db.GetActor(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if existing.Name != name {
			existingMovies, _ = s.listMoviesForActor(ctx, *existing)
		}
	}

	a := &db.Actor{
		Name:      name,
		Aliases:   in.Aliases,
		AvatarURL: strings.TrimSpace(in.AvatarURL),
		Bio:       strings.TrimSpace(in.Bio),
	}
	if existing != nil && db.NormalizeActorName(existing.Name) != db.NormalizeActorName(name) {
		target, targetErr := s.db.GetActorByName(ctx, name)
		if targetErr == nil && target != nil && target.ID != existing.ID {
			// Renaming into an already-existing actor: preserve target's existing metadata unless in explicitly supplies edits.
		} else {
			// Preserve existing sync/cache fields when renaming to a new normalized_name row,
			// then fold the old record into the new one via MergeActors.
			a.AvatarCache = existing.AvatarCache
			a.EmbyPersonID = existing.EmbyPersonID
			a.EmbySyncStatus = existing.EmbySyncStatus
			a.EmbySyncedAt = existing.EmbySyncedAt
			if a.AvatarURL == "" {
				a.AvatarURL = existing.AvatarURL
			}
			if a.Bio == "" {
				a.Bio = existing.Bio
			}
			if len(a.Aliases) == 0 {
				a.Aliases = existing.Aliases
			}
		}
	}

	if err := s.db.UpsertActor(ctx, a); err != nil {
		return nil, err
	}

	var (
		prevExtra   ActorExtra
		nfoSynced   int
		nfoWarnings []string
	)
	if existing != nil && existing.ID != a.ID {
		oldExtra, err := s.getActorExtra(ctx, existing.ID)
		if err != nil {
			return nil, err
		}
		if err := s.db.MergeActors(ctx, a.ID, []int64{existing.ID}); err != nil {
			return nil, err
		}
		_ = s.deleteActorExtra(ctx, existing.ID)
		prevExtra = oldExtra

		affectedIDs := make([]int64, 0, len(existingMovies))
		for _, mv := range existingMovies {
			affectedIDs = append(affectedIDs, mv.ID)
		}
		if len(affectedIDs) > 0 {
			nfoSynced, nfoWarnings = s.syncMoviesNFOAfterActorChange(ctx, affectedIDs)
		}
	} else if existing != nil && existing.ID == a.ID && existing.Name != name {
		affectedIDs, serr := s.db.SyncMediaActorsJSONForActor(ctx, a.ID)
		if serr != nil {
			nfoWarnings = append(nfoWarnings, fmt.Sprintf("同步影片演员名单失败: %v", serr))
		} else if len(affectedIDs) > 0 {
			nfoSynced, nfoWarnings = s.syncMoviesNFOAfterActorChange(ctx, affectedIDs)
		}
	}

	curExtra, err := s.getActorExtra(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	mergedExtra := mergeActorExtras(curExtra, prevExtra)
	if t := strings.TrimSpace(in.TMDBID); t != "" {
		mergedExtra.TMDBID = t
	}
	if in.Photos != nil {
		mergedExtra.Photos = cleanUniqueStrings(in.Photos)
	}
	if mergedExtra.TMDBID != "" || len(mergedExtra.Photos) > 0 || curExtra.TMDBID != "" || len(curExtra.Photos) > 0 || existing != nil && existing.ID != a.ID {
		if err := s.saveActorExtra(ctx, a.ID, mergedExtra); err != nil {
			return nil, err
		}
	}

	fresh, err := s.db.GetActor(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	view := buildActorView(*fresh, mergedExtra)
	view.NFOSynced = nfoSynced
	view.NFOWarnings = nfoWarnings
	return &view, nil
}

// DeleteActor removes an actor index record and its KV extras (leaving media files untouched).
func (s *Service) DeleteActor(ctx context.Context, id int64) error {
	if err := s.ensureDB(); err != nil {
		return err
	}
	if id <= 0 {
		return ErrInvalidActorID
	}
	if err := s.db.DeleteActor(ctx, id); err != nil {
		return err
	}
	if err := s.deleteActorExtra(ctx, id); err != nil {
		return err
	}
	_ = os.Remove(s.actorAvatarAbsPath(id, ""))
	return nil
}

// BatchDeleteActors deletes multiple actor records and optionally removes them from
// affected media_items.actors_json and movie.nfo files so they won't be resurrected on sync.
func (s *Service) BatchDeleteActors(ctx context.Context, ids []int64, removeFromMedia bool) (*BatchDeleteResult, error) {
	return s.BatchDeleteActorsWithOptions(ctx, ids, removeFromMedia, false)
}

// BatchDeleteActorsWithOptions deletes multiple actor records, optionally removes them from
// affected media_items.actors_json and movie.nfo files, and optionally appends their names
// to cfg.Scraper.ActorBlacklist so future syncs/scrapes permanently skip them.
func (s *Service) BatchDeleteActorsWithOptions(ctx context.Context, ids []int64, removeFromMedia bool, addToBlacklist bool) (*BatchDeleteResult, error) {
	if err := s.ensureDB(); err != nil {
		return nil, err
	}
	cleanIDs := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		cleanIDs = append(cleanIDs, id)
	}
	res := &BatchDeleteResult{}
	if len(cleanIDs) == 0 {
		return res, nil
	}

	removedNorms := make(map[string]struct{}, len(cleanIDs)*2)
	affectedSet := make(map[int64]struct{})
	deletedNames := make([]string, 0, len(cleanIDs))

	for _, id := range cleanIDs {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		a, err := s.db.GetActor(ctx, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return res, err
		}
		if removeFromMedia {
			mediaIDs, lerr := s.db.ListMediaItemIDsForActor(ctx, id)
			if lerr != nil {
				return res, lerr
			}
			for _, mid := range mediaIDs {
				if mid > 0 {
					affectedSet[mid] = struct{}{}
				}
			}
		}
		if nk := db.NormalizeActorName(a.Name); nk != "" {
			removedNorms[nk] = struct{}{}
		}
		for _, al := range a.Aliases {
			if nk := db.NormalizeActorName(al); nk != "" {
				removedNorms[nk] = struct{}{}
			}
		}
		if err := s.DeleteActor(ctx, id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return res, err
		}
		res.Deleted++
		if cleanName := strings.TrimSpace(a.Name); cleanName != "" {
			deletedNames = append(deletedNames, cleanName)
		}
	}

	if addToBlacklist && res.Deleted > 0 && len(deletedNames) > 0 {
		cfg, cfgErr := s.db.LoadConfig(ctx)
		if cfgErr != nil {
			return res, cfgErr
		}
		existing := metadata.BuildActorBlacklistSet(cfg.Scraper.ActorBlacklist)
		if existing == nil {
			existing = make(map[string]struct{}, len(deletedNames))
		}
		added := 0
		for _, name := range deletedNames {
			key := metadata.NormalizeActorMatchKey(name)
			if key == "" {
				continue
			}
			if _, dup := existing[key]; dup {
				continue
			}
			existing[key] = struct{}{}
			cfg.Scraper.ActorBlacklist = append(cfg.Scraper.ActorBlacklist, name)
			added++
		}
		if added > 0 {
			if saveErr := s.db.SaveConfig(ctx, cfg); saveErr != nil {
				return res, saveErr
			}
			res.Blacklisted = added
		}
	}

	if removeFromMedia && len(affectedSet) > 0 {
		affectedIDs := make([]int64, 0, len(affectedSet))
		for mid := range affectedSet {
			affectedIDs = append(affectedIDs, mid)
		}
		sort.Slice(affectedIDs, func(i, j int) bool { return affectedIDs[i] < affectedIDs[j] })

		updatedIDs := make([]int64, 0, len(affectedIDs))
		for _, mid := range affectedIDs {
			if err := ctx.Err(); err != nil {
				break
			}
			item, err := s.db.GetMediaItem(ctx, mid)
			if err != nil {
				continue
			}
			remaining := make([]string, 0, len(item.Actors))
			for _, raw := range item.Actors {
				nk := db.NormalizeActorName(raw)
				if nk == "" {
					continue
				}
				if _, removed := removedNorms[nk]; removed {
					continue
				}
				remaining = append(remaining, raw)
			}
			if err := s.db.UpdateMediaItemActorsJSON(ctx, mid, remaining); err != nil {
				res.NFOWarnings = append(res.NFOWarnings, fmt.Sprintf("更新影片 %d 演员名单失败: %v", mid, err))
				continue
			}
			updatedIDs = append(updatedIDs, mid)
		}
		res.AffectedMovies = len(updatedIDs)
		if len(updatedIDs) > 0 {
			nfoSynced, nfoWarns := s.syncMoviesNFOAfterActorChange(ctx, updatedIDs)
			res.NFOSynced = nfoSynced
			res.NFOWarnings = append(res.NFOWarnings, nfoWarns...)
		}
	}
	return res, nil
}

// FindConflicts detects actor records with overlapping normalized names or aliases.
func (s *Service) FindConflicts(ctx context.Context) ([]db.ActorConflict, error) {
	if err := s.ensureDB(); err != nil {
		return nil, err
	}
	return s.db.FindActorConflicts(ctx)
}

// PreviewMerge computes the exact aliases, portrait, bio, extras, and affected movies
// that MergeActors(targetID, sourceIDs) will produce.
func (s *Service) PreviewMerge(ctx context.Context, targetID int64, sourceIDs []int64) (*MergePreview, error) {
	if err := s.ensureDB(); err != nil {
		return nil, err
	}
	if targetID <= 0 {
		return nil, errors.New("target actor id must be positive")
	}

	target, err := s.db.GetActor(ctx, targetID)
	if err != nil {
		return nil, err
	}
	targetExtra, err := s.getActorExtra(ctx, target.ID)
	if err != nil {
		return nil, err
	}

	cleanSources := deduplicateSourceIDs(targetID, sourceIDs)
	sources := make([]db.Actor, 0, len(cleanSources))
	sourceExtras := make([]ActorExtra, 0, len(cleanSources))
	for _, srcID := range cleanSources {
		src, err := s.db.GetActor(ctx, srcID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("source actor %d: %w", srcID, sql.ErrNoRows)
			}
			return nil, err
		}
		srcExtra, err := s.getActorExtra(ctx, src.ID)
		if err != nil {
			return nil, err
		}
		sources = append(sources, *src)
		sourceExtras = append(sourceExtras, srcExtra)
	}

	mergedAliases := append([]string(nil), target.Aliases...)
	avatarURL := strings.TrimSpace(target.AvatarURL)
	avatarCache := strings.TrimSpace(target.AvatarCache)
	bio := strings.TrimSpace(target.Bio)
	mergedExtra := ActorExtra{
		TMDBID: strings.TrimSpace(targetExtra.TMDBID),
		Photos: cleanUniqueStrings(targetExtra.Photos),
	}

	affectedByID := make(map[int64]LinkedMovie)
	for i, src := range sources {
		mergedAliases = append(mergedAliases, src.Name)
		mergedAliases = append(mergedAliases, src.Aliases...)
		if avatarURL == "" && strings.TrimSpace(src.AvatarURL) != "" {
			avatarURL = strings.TrimSpace(src.AvatarURL)
		}
		if avatarCache == "" && strings.TrimSpace(src.AvatarCache) != "" {
			avatarCache = strings.TrimSpace(src.AvatarCache)
		}
		if bio == "" && strings.TrimSpace(src.Bio) != "" {
			bio = strings.TrimSpace(src.Bio)
		}
		mergedExtra = mergeActorExtras(mergedExtra, sourceExtras[i])

		srcMovies, err := s.listMoviesForActor(ctx, src)
		if err != nil {
			return nil, err
		}
		for _, mv := range srcMovies {
			affectedByID[mv.ID] = mv
		}
	}

	affected := make([]LinkedMovie, 0, len(affectedByID))
	for _, mv := range affectedByID {
		affected = append(affected, mv)
	}
	sort.Slice(affected, func(i, j int) bool {
		return affected[i].ID < affected[j].ID
	})

	finalAliases := cleanActorAliases(target.Name, mergedAliases)
	if mergedExtra.Photos == nil {
		mergedExtra.Photos = []string{}
	}

	return &MergePreview{
		TargetID:       target.ID,
		SourceIDs:      cleanSources,
		TargetName:     target.Name,
		MergedAliases:  finalAliases,
		AvatarURL:      avatarURL,
		AvatarCache:    avatarCache,
		Bio:            bio,
		TMDBID:         mergedExtra.TMDBID,
		Photos:         mergedExtra.Photos,
		AffectedMovies: affected,
		AffectedCount:  len(affected),
	}, nil
}

// MergeActors previews the merge, executes db.MergeActors transactionally,
// fills empty target avatar/bio from sources, and migrates KV extras.
func (s *Service) MergeActors(ctx context.Context, targetID int64, sourceIDs []int64) (*MergePreview, error) {
	preview, err := s.PreviewMerge(ctx, targetID, sourceIDs)
	if err != nil {
		return nil, err
	}
	if len(preview.SourceIDs) == 0 {
		return preview, nil
	}

	if err := s.db.MergeActors(ctx, targetID, preview.SourceIDs); err != nil {
		return nil, err
	}

	target, err := s.db.GetActor(ctx, targetID)
	if err != nil {
		return nil, err
	}
	needsUpdate := false
	if strings.TrimSpace(target.AvatarURL) == "" && preview.AvatarURL != "" {
		target.AvatarURL = preview.AvatarURL
		needsUpdate = true
	}
	if strings.TrimSpace(target.AvatarCache) == "" && preview.AvatarCache != "" {
		target.AvatarCache = preview.AvatarCache
		needsUpdate = true
	}
	if strings.TrimSpace(target.Bio) == "" && preview.Bio != "" {
		target.Bio = preview.Bio
		needsUpdate = true
	}
	if needsUpdate {
		if err := s.db.UpsertActor(ctx, target); err != nil {
			return nil, err
		}
	}

	if preview.TMDBID != "" || len(preview.Photos) > 0 {
		if err := s.saveActorExtra(ctx, targetID, ActorExtra{
			TMDBID: preview.TMDBID,
			Photos: preview.Photos,
		}); err != nil {
			return nil, err
		}
	}
	for _, srcID := range preview.SourceIDs {
		_ = s.deleteActorExtra(ctx, srcID)
	}
	if len(preview.AffectedMovies) > 0 {
		affectedIDs := make([]int64, 0, len(preview.AffectedMovies))
		for _, mv := range preview.AffectedMovies {
			affectedIDs = append(affectedIDs, mv.ID)
		}
		preview.NFOSynced, preview.NFOWarnings = s.syncMoviesNFOAfterActorChange(ctx, affectedIDs)
	}
	return preview, nil
}

func (s *Service) listMoviesForActor(ctx context.Context, actor db.Actor) ([]LinkedMovie, error) {
	out := make([]LinkedMovie, 0)
	page := 1
	for {
		items, total, err := s.db.QueryMediaItems(ctx, db.MediaFilter{
			Actor:    actor.Name,
			Page:     page,
			PageSize: mediaPageSize,
		})
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			break
		}
		for _, item := range items {
			links, err := s.db.ListMediaActors(ctx, item.ID)
			if err != nil {
				return nil, err
			}
			linked := false
			for _, ln := range links {
				if ln.ActorID == actor.ID {
					linked = true
					break
				}
			}
			if !linked {
				continue
			}
			title := strings.TrimSpace(item.TranslatedTitle)
			if title == "" {
				title = strings.TrimSpace(item.Title)
			}
			if title == "" {
				title = strings.TrimSpace(item.OriginalTitle)
			}
			out = append(out, LinkedMovie{
				ID:          item.ID,
				Number:      item.Number,
				Title:       title,
				ReleaseDate: item.ReleaseDate,
				Year:        item.Year,
			})
		}
		if (page-1)*mediaPageSize+len(items) >= total || len(items) < mediaPageSize {
			break
		}
		page++
	}
	return out, nil
}

func (s *Service) getActorExtra(ctx context.Context, actorID int64) (ActorExtra, error) {
	raw, ok, err := s.db.GetKV(ctx, extraKVKey(actorID))
	if err != nil {
		return ActorExtra{Photos: []string{}}, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return ActorExtra{Photos: []string{}}, nil
	}
	var extra ActorExtra
	if err := json.Unmarshal([]byte(raw), &extra); err != nil {
		return ActorExtra{Photos: []string{}}, nil
	}
	extra.TMDBID = strings.TrimSpace(extra.TMDBID)
	extra.Photos = cleanUniqueStrings(extra.Photos)
	return extra, nil
}

func (s *Service) saveActorExtra(ctx context.Context, actorID int64, extra ActorExtra) error {
	extra.TMDBID = strings.TrimSpace(extra.TMDBID)
	extra.Photos = cleanUniqueStrings(extra.Photos)
	if extra.TMDBID == "" && len(extra.Photos) == 0 {
		return s.deleteActorExtra(ctx, actorID)
	}
	b, err := json.Marshal(extra)
	if err != nil {
		return err
	}
	return s.db.SetKV(ctx, extraKVKey(actorID), string(b))
}

func (s *Service) deleteActorExtra(ctx context.Context, actorID int64) error {
	_, ok, err := s.db.GetKV(ctx, extraKVKey(actorID))
	if err != nil || !ok {
		return err
	}
	return s.db.SetKV(ctx, extraKVKey(actorID), "")
}

func extraKVKey(actorID int64) string {
	return fmt.Sprintf("%s%d", actorExtraKVPrefix, actorID)
}

func buildActorView(a db.Actor, extra ActorExtra) ActorView {
	if a.Aliases == nil {
		a.Aliases = []string{}
	}
	photos := extra.Photos
	if photos == nil {
		photos = []string{}
	}
	return ActorView{
		Actor:           a,
		TMDBID:          strings.TrimSpace(extra.TMDBID),
		Photos:          photos,
		IsMaleCandidate: metadata.IsKnownJAVMaleActor(a.Name),
	}
}

func mergeActorExtras(base, incoming ActorExtra) ActorExtra {
	out := ActorExtra{
		TMDBID: strings.TrimSpace(base.TMDBID),
		Photos: cleanUniqueStrings(base.Photos),
	}
	if out.TMDBID == "" {
		out.TMDBID = strings.TrimSpace(incoming.TMDBID)
	}
	if len(incoming.Photos) > 0 {
		combined := append(append([]string(nil), out.Photos...), incoming.Photos...)
		out.Photos = cleanUniqueStrings(combined)
	}
	return out
}

func deduplicateSourceIDs(targetID int64, sourceIDs []int64) []int64 {
	clean := make([]int64, 0, len(sourceIDs))
	seen := map[int64]struct{}{targetID: {}}
	for _, id := range sourceIDs {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
	}
	return clean
}

func cleanUniqueActorNames(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		trimmed := strings.TrimSpace(raw)
		norm := db.NormalizeActorName(trimmed)
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func cleanActorAliases(primaryName string, in []string) []string {
	primaryNorm := db.NormalizeActorName(primaryName)
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		trimmed := strings.TrimSpace(raw)
		normName := db.NormalizeActorName(trimmed)
		if normName == "" || normName == primaryNorm {
			continue
		}
		if _, dup := seen[normName]; dup {
			continue
		}
		seen[normName] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func cleanUniqueStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func (s *Service) actorAvatarRelPath(actorID int64) string {
	return filepath.ToSlash(filepath.Join("actors", fmt.Sprintf("%d.jpg", actorID)))
}

func (s *Service) actorAvatarAbsPath(actorID int64, avatarCache string) string {
	rel := strings.TrimSpace(avatarCache)
	if rel != "" {
		if filepath.IsAbs(rel) {
			return rel
		}
		return filepath.Join(s.dataDir, filepath.FromSlash(rel))
	}
	return filepath.Join(s.dataDir, "actors", fmt.Sprintf("%d.jpg", actorID))
}
