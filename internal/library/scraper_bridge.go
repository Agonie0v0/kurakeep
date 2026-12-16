package library

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/nfo"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/scraper/plugins"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/translator"
)

// dbCacheStore adapts *db.DB's scrape_cache table to scraper.CacheStore.
type dbCacheStore struct {
	db *db.DB
}

func (c dbCacheStore) Get(ctx context.Context, provider, key string) ([]byte, bool, error) {
	if c.db == nil {
		return nil, false, nil
	}
	entry, ok, err := c.db.GetScrapeCache(ctx, provider, key)
	if err != nil || !ok || entry == nil || !entry.Found {
		return nil, false, err
	}
	return []byte(entry.PayloadJSON), true, nil
}

func (c dbCacheStore) Set(ctx context.Context, provider, key string, payload []byte, ttl time.Duration) error {
	if c.db == nil {
		return nil
	}
	return c.db.SetScrapeCache(ctx, provider, key, string(payload), true, ttl)
}

// NewScraperEngine builds a *scraper.Engine from 2.0 AppConfig (Scraper + Translator + TPDB) and DB scrape_cache.
func NewScraperEngine(cfg config.AppConfig, d *db.DB) (*scraper.Engine, error) {
	return NewScraperEngineWithHTTP(cfg, d, nil)
}

// NewScraperEngineWithHTTP builds a *scraper.Engine with an optional http.Client override (tests).
func NewScraperEngineWithHTTP(cfg config.AppConfig, d *db.DB, httpClient *http.Client) (*scraper.Engine, error) {
	sc := cfg.Scraper
	providers := make(map[string]scraper.ProviderSettings, len(sc.Providers)+1)
	for rawName, p := range sc.Providers {
		name := strings.ToUpper(strings.TrimSpace(rawName))
		if name == "" {
			continue
		}
		providers[name] = scraper.ProviderSettings{
			Enabled:        p.Enabled,
			BaseURL:        p.BaseURL,
			APIKey:         p.APIKey,
			APISecret:      p.Token,
			Cookie:         p.Cookie,
			Headers:        p.Headers,
			TimeoutSec:     p.TimeoutSec,
			MaxConcurrency: sc.MaxConcurrency,
			CooldownSec:    sc.CooldownSec,
			Extra:          p.Extra,
		}
	}
	if _, hasTPDB := providers["TPDB"]; !hasTPDB && (cfg.TPDB.Enabled || strings.TrimSpace(cfg.TPDB.APIKey) != "") {
		providers["TPDB"] = scraper.ProviderSettings{
			Enabled:    cfg.TPDB.Enabled,
			BaseURL:    cfg.TPDB.BaseURL,
			APIKey:     cfg.TPDB.APIKey,
			TimeoutSec: cfg.TPDB.TimeoutSec,
		}
	}

	customPlugins := make([]plugins.Config, 0, len(sc.CustomPlugins))
	for _, pl := range sc.CustomPlugins {
		if !pl.Enabled {
			continue
		}
		customPlugins = append(customPlugins, plugins.Config{
			ID:             pl.ID,
			Name:           pl.Name,
			Type:           pl.Kind,
			Enabled:        pl.Enabled,
			AllowedDomains: slices.Clone(pl.AllowedDomains),
			SearchURL:      pl.URLTemplate,
			Headers:        pl.Headers,
			Rules:          pl.Rules,
			Script:         pl.Script,
			TimeoutSec:     pl.TimeoutSec,
			MaxBytes:       pl.MaxBytes,
		})
	}

	var tr *translator.Translator
	if cfg.Translator.Enabled {
		tr = translator.New(translator.Options{
			Enabled:          cfg.Translator.Enabled,
			Provider:         cfg.Translator.Provider,
			BaseURL:          cfg.Translator.BaseURL,
			APIKey:           cfg.Translator.APIKey,
			Model:            cfg.Translator.Model,
			TargetLang:       cfg.Translator.TargetLang,
			TranslateTitle:   cfg.Translator.TranslateTitle,
			TranslateSummary: cfg.Translator.TranslateSummary,
			TimeoutSec:       cfg.Translator.TimeoutSec,
			ProxyURL:         sc.ProxyURL,
			PreserveActors:   cfg.Translator.PreserveActors,
			Glossary:         cfg.Translator.Glossary,
			HTTPClient:       httpClient,
		})
	}

	var cache scraper.CacheStore
	if d != nil && sc.CacheTTLHours > 0 {
		cache = dbCacheStore{db: d}
	}

	return scraper.New(scraper.Config{
		TimeoutSec:       sc.TimeoutSec,
		ProxyURL:         sc.ProxyURL,
		UserAgent:        sc.UserAgent,
		CacheTTL:         time.Duration(sc.CacheTTLHours) * time.Hour,
		MaxConcurrency:   sc.MaxConcurrency,
		CooldownSec:      sc.CooldownSec,
		ProviderPriority: slices.Clone(sc.ProviderPriority),
		FieldPriorities:  sc.FieldPriorities,
		Providers:        providers,
		CustomPlugins:    customPlugins,
		ActorAliasMap:    sc.ActorAliasMap,
		TagAliasMap:      sc.TagAliasMap,
		TagBlacklist:     sc.TagBlacklist,
		Translator:       tr,
		Cache:            cache,
		HTTPClient:       httpClient,
	})
}

func itemToMetadataMovie(it *db.MediaItem) *metadata.Movie {
	if it == nil {
		return nil
	}
	return &metadata.Movie{
		ID:                it.ProviderID,
		Number:            it.Number,
		OriginalNumber:    it.OriginalNumber,
		Title:             it.Title,
		OriginalTitle:     it.OriginalTitle,
		TranslatedTitle:   it.TranslatedTitle,
		Summary:           it.Summary,
		OriginalSummary:   it.OriginalSummary,
		TranslatedSummary: it.TranslatedSummary,
		Provider:          it.Provider,
		Homepage:          it.Homepage,
		Director:          it.Director,
		Actors:            slices.Clone(it.Actors),
		Maker:             it.Maker,
		Label:             it.Label,
		Series:            it.Series,
		Genres:            slices.Clone(it.Genres),
		Tags:              slices.Clone(it.Tags),
		Runtime:           it.Runtime,
		ReleaseDate:       it.ReleaseDate,
		LockedFields:      slices.Clone(it.LockedFields),
	}
}

func itemToNFODoc(it *db.MediaItem) *nfo.Document {
	if it == nil {
		return &nfo.Document{}
	}
	doc := &nfo.Document{
		Title:         firstNonEmpty(it.TranslatedTitle, it.Title, it.OriginalTitle, it.Number),
		OriginalTitle: firstNonEmpty(it.OriginalTitle, it.Title),
		Plot:          firstNonEmpty(it.TranslatedSummary, it.Summary, it.OriginalSummary),
		Premiered:     it.ReleaseDate,
		ReleaseDate:   it.ReleaseDate,
		Runtime:       it.Runtime,
		Num:           it.Number,
		ID:            firstNonEmpty(it.ProviderID, it.Number),
		Studio:        it.Maker,
		Maker:         it.Maker,
		Label:         it.Label,
		Set:           it.Series,
		Director:      it.Director,
		Genres:        slices.Clone(it.Genres),
		Tags:          uniqueStrings(append(slices.Clone(it.Tags), it.UserTags...)),
	}
	if it.Year > 0 {
		doc.Year = strconv.Itoa(it.Year)
	} else if len(it.ReleaseDate) >= 4 {
		doc.Year = it.ReleaseDate[:4]
	}
	for i, name := range it.Actors {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		doc.Actors = append(doc.Actors, nfo.Actor{Name: name, Order: i + 1})
	}
	if it.UserRating > 0 {
		doc.Rating = float64(it.UserRating)
	}
	if it.IngestedAt > 0 {
		doc.DateAdded = time.Unix(it.IngestedAt, 0).Format("2006-01-02 15:04:05")
	}
	return doc
}

func movieToNFODoc(m *metadata.Movie, hasPoster, hasThumb, hasFanart, hasTrailer bool) *nfo.Document {
	if m == nil {
		return &nfo.Document{}
	}
	doc := &nfo.Document{
		Title:         firstNonEmpty(m.TranslatedTitle, m.Title, m.OriginalTitle, m.Number),
		OriginalTitle: firstNonEmpty(m.OriginalTitle, m.Title),
		Plot:          firstNonEmpty(m.TranslatedSummary, m.Summary, m.OriginalSummary),
		Premiered:     m.ReleaseDate,
		ReleaseDate:   m.ReleaseDate,
		Runtime:       m.Runtime,
		Rating:        m.Score,
		Num:           m.Number,
		ID:            firstNonEmpty(m.ID, m.Number),
		Studio:        m.Maker,
		Maker:         m.Maker,
		Label:         m.Label,
		Set:           m.Series,
		Director:      m.Director,
		Genres:        slices.Clone(m.Genres),
		Tags:          slices.Clone(m.Tags),
	}
	if len(m.ReleaseDate) >= 4 {
		doc.Year = m.ReleaseDate[:4]
	}
	for i, name := range m.Actors {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		doc.Actors = append(doc.Actors, nfo.Actor{Name: name, Order: i + 1})
	}
	if hasPoster {
		doc.Poster = "poster.jpg"
	}
	if hasThumb {
		doc.Thumb = "thumb.jpg"
	} else if hasPoster {
		doc.Thumb = "poster.jpg"
	}
	if hasFanart {
		doc.Fanart = []string{"fanart.jpg"}
	}
	if hasTrailer {
		doc.Trailer = "trailer.mp4"
	}
	if m.Provider != "" && m.ID != "" {
		doc.UniqueIDs = []nfo.UniqueID{{Type: strings.ToLower(m.Provider), Value: m.ID, Default: true}}
	}
	return doc
}

// applyNFODocToItem updates item fields from a parsed NFO document. When respectLocks is true,
// locked fields (or all fields when doc.LockData is false and item has locks) are preserved.
func applyNFODocToItem(it *db.MediaItem, doc *nfo.Document, respectLocks bool) {
	if it == nil || doc == nil {
		return
	}
	locked := func(field string) bool {
		return respectLocks && nfo.IsLocked(it.LockedFields, field)
	}
	if !locked("num") && strings.TrimSpace(doc.Num) != "" {
		it.Number = strings.TrimSpace(doc.Num)
		if it.OriginalNumber == "" {
			it.OriginalNumber = it.Number
		}
	}
	if !locked("id") && strings.TrimSpace(doc.ID) != "" {
		it.ProviderID = strings.TrimSpace(doc.ID)
	}
	if !locked("title") && strings.TrimSpace(doc.Title) != "" {
		it.Title = strings.TrimSpace(doc.Title)
		it.TranslatedTitle = it.Title
	}
	if !locked("originaltitle") && strings.TrimSpace(doc.OriginalTitle) != "" {
		it.OriginalTitle = strings.TrimSpace(doc.OriginalTitle)
		if it.Title == "" {
			it.Title = it.OriginalTitle
		}
	}
	if !locked("plot") && strings.TrimSpace(doc.Plot) != "" {
		it.Summary = strings.TrimSpace(doc.Plot)
		it.TranslatedSummary = it.Summary
	} else if !locked("outline") && it.Summary == "" && strings.TrimSpace(doc.Outline) != "" {
		it.Summary = strings.TrimSpace(doc.Outline)
	}
	if !locked("premiered") && !locked("releasedate") {
		rd := firstNonEmpty(doc.Premiered, doc.ReleaseDate)
		if rd != "" {
			it.ReleaseDate = rd
		}
	}
	if !locked("year") {
		if y, err := strconv.Atoi(strings.TrimSpace(doc.Year)); err == nil && y > 0 {
			it.Year = y
		} else if len(it.ReleaseDate) >= 4 {
			if y, err := strconv.Atoi(it.ReleaseDate[:4]); err == nil && y > 0 {
				it.Year = y
			}
		}
	}
	if !locked("runtime") && doc.Runtime > 0 {
		it.Runtime = doc.Runtime
	}
	if !locked("director") && strings.TrimSpace(doc.Director) != "" {
		it.Director = strings.TrimSpace(doc.Director)
	}
	if !locked("maker") && !locked("studio") {
		if mk := firstNonEmpty(doc.Maker, doc.Studio); mk != "" {
			it.Maker = mk
		}
	}
	if !locked("label") && strings.TrimSpace(doc.Label) != "" {
		it.Label = strings.TrimSpace(doc.Label)
	}
	if !locked("set") && strings.TrimSpace(doc.Set) != "" {
		it.Series = strings.TrimSpace(doc.Set)
	}
	if !locked("genres") && len(doc.Genres) > 0 {
		it.Genres = uniqueStrings(doc.Genres)
	}
	if !locked("tags") && len(doc.Tags) > 0 {
		it.Tags = uniqueStrings(doc.Tags)
	}
	if !locked("actors") && len(doc.Actors) > 0 {
		names := make([]string, 0, len(doc.Actors))
		for _, a := range doc.Actors {
			if n := strings.TrimSpace(a.Name); n != "" {
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			it.Actors = uniqueStrings(names)
		}
	}
}

// applyMovieToItemRespectingLocks copies scraped metadata.Movie fields onto it while preserving any locked field.
func applyMovieToItemRespectingLocks(it *db.MediaItem, mv *metadata.Movie) {
	if it == nil || mv == nil {
		return
	}
	locked := func(fields ...string) bool {
		for _, f := range fields {
			if nfo.IsLocked(it.LockedFields, f) {
				return true
			}
		}
		return false
	}
	if !locked("num") && strings.TrimSpace(mv.Number) != "" {
		it.Number = strings.TrimSpace(mv.Number)
	}
	if strings.TrimSpace(mv.OriginalNumber) != "" && it.OriginalNumber == "" {
		it.OriginalNumber = strings.TrimSpace(mv.OriginalNumber)
	}
	if strings.TrimSpace(mv.Provider) != "" {
		it.Provider = strings.TrimSpace(mv.Provider)
	}
	if !locked("id") && strings.TrimSpace(mv.ID) != "" {
		it.ProviderID = strings.TrimSpace(mv.ID)
	}
	if strings.TrimSpace(mv.Homepage) != "" {
		it.Homepage = strings.TrimSpace(mv.Homepage)
	}
	if !locked("title") {
		if t := firstNonEmpty(mv.TranslatedTitle, mv.Title); t != "" {
			it.Title = t
		}
		if strings.TrimSpace(mv.TranslatedTitle) != "" {
			it.TranslatedTitle = strings.TrimSpace(mv.TranslatedTitle)
		}
	}
	if !locked("originaltitle") && firstNonEmpty(mv.OriginalTitle, mv.Title) != "" {
		it.OriginalTitle = firstNonEmpty(mv.OriginalTitle, mv.Title)
	}
	if !locked("plot") {
		if s := firstNonEmpty(mv.TranslatedSummary, mv.Summary); s != "" {
			it.Summary = s
		}
		if strings.TrimSpace(mv.TranslatedSummary) != "" {
			it.TranslatedSummary = strings.TrimSpace(mv.TranslatedSummary)
		}
		if strings.TrimSpace(mv.OriginalSummary) != "" {
			it.OriginalSummary = strings.TrimSpace(mv.OriginalSummary)
		}
	}
	if !locked("premiered", "releasedate") && strings.TrimSpace(mv.ReleaseDate) != "" {
		it.ReleaseDate = strings.TrimSpace(mv.ReleaseDate)
	}
	if !locked("year") && len(it.ReleaseDate) >= 4 {
		if y, err := strconv.Atoi(it.ReleaseDate[:4]); err == nil && y > 0 {
			it.Year = y
		}
	}
	if !locked("runtime") && mv.Runtime > 0 {
		it.Runtime = mv.Runtime
	}
	if !locked("director") && strings.TrimSpace(mv.Director) != "" {
		it.Director = strings.TrimSpace(mv.Director)
	}
	if !locked("maker", "studio") && strings.TrimSpace(mv.Maker) != "" {
		it.Maker = strings.TrimSpace(mv.Maker)
	}
	if !locked("label") && strings.TrimSpace(mv.Label) != "" {
		it.Label = strings.TrimSpace(mv.Label)
	}
	if !locked("set") && strings.TrimSpace(mv.Series) != "" {
		it.Series = strings.TrimSpace(mv.Series)
	}
	if !locked("genres") && len(mv.Genres) > 0 {
		it.Genres = uniqueStrings(mv.Genres)
	}
	if !locked("tags") && len(mv.Tags) > 0 {
		it.Tags = uniqueStrings(mv.Tags)
	}
	if !locked("actors") && len(mv.Actors) > 0 {
		it.Actors = uniqueStrings(mv.Actors)
	}
	if len(mv.FieldTraces) > 0 {
		if raw, err := json.Marshal(mv.FieldTraces); err == nil {
			it.FieldTracesJSON = string(raw)
		}
	}
}

func effectiveArtworkConfig(cfg config.AppConfig, categoryID string) config.ArtworkConfig {
	art := cfg.Artwork
	if cat, ok := cfg.CategoryByID(categoryID); ok {
		if cat.WatermarkOverride != nil {
			art.WatermarkEnabled = *cat.WatermarkOverride
		}
		if cat.ExtraFanartEnabled != nil {
			art.DownloadExtrafanart = *cat.ExtraFanartEnabled
		}
		if cat.TrailerEnabled != nil {
			art.DownloadTrailer = *cat.TrailerEnabled
		}
		if cat.NfoEnabled != nil {
			art.GenerateNFO = *cat.NfoEnabled
		}
	}
	return art
}

func badgesForItem(it *db.MediaItem, configured []string) []string {
	if it == nil {
		return nil
	}
	var allowed map[string]bool
	if len(configured) > 0 {
		allowed = make(map[string]bool, len(configured))
		for _, b := range configured {
			allowed[strings.ToUpper(strings.TrimSpace(b))] = true
		}
	}
	want := func(b string) bool { return allowed == nil || allowed[b] }

	var out []string
	tier := strings.ToUpper(strings.TrimSpace(it.QualityTier))
	if tier == "8K" && want("8K") {
		out = append(out, "8K")
	} else if tier == "4K" && want("4K") {
		out = append(out, "4K")
	}
	if it.IsHDR && want("HDR") {
		out = append(out, "HDR")
	}
	if it.IsVR && want("VR") {
		out = append(out, "VR")
	}
	if it.HasSubtitle && want("SUB") {
		out = append(out, "SUB")
	}
	if it.IsUncensored && want("UC") {
		out = append(out, "UC")
	}
	return out
}

func artworkOptsForItem(art config.ArtworkConfig, it *db.MediaItem) artwork.Options {
	return artwork.Options{
		SmartFaceCrop:     art.SmartFaceCrop,
		Watermark:         art.WatermarkEnabled,
		WatermarkPosition: art.WatermarkPosition,
		WatermarkStyle:    art.WatermarkStyle,
		Badges:            badgesForItem(it, art.WatermarkBadges),
		PreferHD:          art.PreferHDPoster,
		MaxExtraFanart:    art.MaxExtrafanart,
	}.Normalize()
}

func artworkDeliveryMode(cfg config.AppConfig, ic *itemContext, art config.ArtworkConfig) string {
	mode := strings.ToLower(strings.TrimSpace(art.Mode))
	if mode == "" {
		mode = strings.ToLower(strings.TrimSpace(cfg.Cover.Mode))
	}
	if ic != nil && ic.root != nil && strings.EqualFold(ic.root.Backend, config.BackendLocal) {
		// For indexed local roots whose target_dir lives directly on the local filesystem,
		// delivering via cloud mode writes directly into target_dir (through LocalClient.ReplaceFile).
		if mode == "" || mode == config.ArtworkModeLocalStrm {
			if strings.TrimSpace(cfg.Cover.LocalStrmRoot) == "" {
				return config.ArtworkModeCloud
			}
		}
	}
	if mode == "" {
		return config.ArtworkModeLocalStrm
	}
	return mode
}

func (s *Service) deliverFile(
	ctx context.Context,
	ic *itemContext,
	art config.ArtworkConfig,
	relFile string,
	data []byte,
	overwrite string,
) ([]string, []string, error) {
	if s.cover == nil {
		return nil, nil, fmt.Errorf("cover service not configured")
	}
	mode := artworkDeliveryMode(ic.cfg, ic, art)
	metaRoot := firstNonEmpty(art.MetadataRoot, ic.cfg.Cover.LocalStrmRoot)
	pacer := storage.NewPacerFromConfig(ic.cfg.Engine, false, nil)
	return s.cover.DeliverArtifact(ctx, ic.cfg.Cover.LocalStrmRoot, metaRoot, mode, ic.relDir, ic.item.TargetDirID, relFile, data, overwrite, ic.client, pacer)
}

func (s *Service) saveArtworkCache(itemID int64, posterJPEG, fanartJPEG []byte) string {
	if s.cover == nil || itemID <= 0 || len(posterJPEG) == 0 {
		return ""
	}
	// Cache key uses media_item_id prefixed via SaveCache (or negative/offset? No: SaveCache takes any positive ID;
	// use item.HistoryID when >0 else itemID+1_000_000_000? Even cleaner: write via SaveCache(cacheID) and record cache_file in media_assets!).
	name, err := s.cover.SaveCache(cacheKeyID(itemID), posterJPEG, fanartJPEG)
	if err != nil {
		return ""
	}
	return name
}

func cacheKeyID(itemID int64) int64 {
	// Namespace media_item artwork caches away from legacy history IDs while still positive for SaveCache.
	return 1_000_000_000 + itemID
}

func (s *Service) fetchRemoteArtworkImages(ctx context.Context, mv *metadata.Movie, preferHD bool) (posterImg, fanartImg image.Image, posterURL, fanartURL string, warnings []string) {
	if mv == nil || s.opts.Images == nil {
		return nil, nil, "", "", nil
	}
	var posterCands []string
	if preferHD {
		posterCands = uniqueStrings([]string{mv.HDPosterURL, mv.PosterURL, mv.BigCoverURL, mv.CoverURL, mv.BigThumbURL, mv.ThumbURL})
	} else {
		posterCands = uniqueStrings([]string{mv.PosterURL, mv.HDPosterURL, mv.CoverURL, mv.BigCoverURL, mv.ThumbURL, mv.BigThumbURL})
	}
	for _, u := range posterCands {
		img, _, err := s.opts.Images.DownloadImage(ctx, u)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("download poster %s: %v", u, err))
			continue
		}
		posterImg = img
		posterURL = u
		break
	}
	fanartCands := uniqueStrings([]string{mv.BigCoverURL, mv.CoverURL, mv.BigThumbURL, mv.ThumbURL, mv.PosterURL})
	for _, u := range fanartCands {
		if u == posterURL && posterImg != nil {
			fanartImg = posterImg
			fanartURL = u
			break
		}
		img, _, err := s.opts.Images.DownloadImage(ctx, u)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("download fanart %s: %v", u, err))
			continue
		}
		fanartImg = img
		fanartURL = u
		break
	}
	return posterImg, fanartImg, posterURL, fanartURL, warnings
}

func (s *Service) syncActorsFromItem(ctx context.Context, itemID int64, actorNames []string) {
	if s.db == nil || itemID <= 0 {
		return
	}
	links := make([]db.MediaActorLink, 0, len(actorNames))
	for i, name := range uniqueStrings(actorNames) {
		links = append(links, db.MediaActorLink{Name: name, SortOrder: i + 1})
	}
	_ = s.db.SetMediaActors(ctx, itemID, links)
}

// Keep the bytes we delivered as the expected contents. An unrelated file can
// appear at the same path before ListDir returns and must fail later checks.
func targetDeliveryIdentity(ctx context.Context, ic *itemContext, delivered []string, rel string, data []byte) fileIdentity {
	if ic.client == nil || ic.item.TargetDirID == "" || !slices.Contains(delivered, "cloud:"+rel) {
		return fileIdentity{}
	}
	parent := ic.item.TargetDirID
	parts := strings.Split(rel, "/")
	for i, name := range parts {
		entries, err := ic.client.ListDir(ctx, parent)
		if err != nil {
			return fileIdentity{}
		}
		idx := slices.IndexFunc(entries, func(e storage.Entry) bool { return e.Name == name })
		if idx < 0 {
			return fileIdentity{}
		}
		e := entries[idx]
		if i == len(parts)-1 {
			if e.IsDir || e.Size != int64(len(data)) {
				return fileIdentity{}
			}
			return fileIdentity{name: e.Name, id: e.ID, size: e.Size, mtime: e.Mtime, fp: fmt.Sprintf("sha256:%x", sha256.Sum256(data))}
		}
		if !e.IsDir {
			return fileIdentity{}
		}
		parent = e.ID
	}
	return fileIdentity{}
}

func (s *Service) recordArtworkDelivery(ctx context.Context, ic *itemContext, delivered []string, rel string, data []byte, kind, key, sourceURL, cacheFile, provider string, w, h int) {
	status := "present"
	if len(delivered) == 0 {
		status = "failed"
	}
	target := targetDeliveryIdentity(ctx, ic, delivered, rel, data)
	var localPath string
	if slices.Contains(delivered, "cloud:"+rel) {
		localPath = joinSlash(ic.item.TargetDir, rel)
	}
	s.recordAssetWithMeta(ctx, ic.item.ID, kind, key, sourceURL, localPath, target.id, cacheFile, status, provider, "", w, h, int64(len(data)), target.mtime, target.fp)
}

func (s *Service) recordAssetWithMeta(ctx context.Context, itemID int64, kind, key, sourceURL, localPath, cloudFileID, cacheFile, status, provider, errMsg string, w, h int, size, mtime int64, fingerprint string) {
	if s.db == nil || itemID <= 0 {
		return
	}
	_ = s.db.UpsertMediaAsset(ctx, &db.MediaAsset{
		MediaItemID: itemID,
		Kind:        kind,
		AssetKey:    key,
		SourceURL:   sourceURL,
		LocalPath:   localPath,
		CloudFileID: cloudFileID,
		CacheFile:   cacheFile,
		Width:       w,
		Height:      h,
		Size:        size,
		Mtime:       mtime,
		Fingerprint: fingerprint,
		Status:      status,
		Provider:    provider,
		ErrorMsg:    errMsg,
	})
}
