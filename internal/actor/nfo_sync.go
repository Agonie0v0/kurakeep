package actor

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/nfo"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/strm"
)

const maxActorReadNFOSize int64 = 10 << 20

func (s *Service) syncMoviesNFOAfterActorChange(ctx context.Context, movieIDs []int64) (int, []string) {
	if s == nil || s.db == nil || len(movieIDs) == 0 {
		return 0, nil
	}
	uniqueIDs := make([]int64, 0, len(movieIDs))
	seen := make(map[int64]struct{}, len(movieIDs))
	for _, id := range movieIDs {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return 0, nil
	}

	var (
		cfg          config.AppConfig
		configLoaded bool
		warnings     []string
	)
	if s.loadConfig != nil {
		loaded, err := s.loadConfig(ctx)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("加载配置失败，仅同步数据库 NFO: %v", err))
		} else {
			cfg = loaded
			configLoaded = true
		}
	}

	storageFn := s.storageFactory
	if storageFn == nil {
		storageFn = storage.NewClientFromConfig
	}
	covSvc := cover.NewService(s.dataDir)
	rootsCache := make(map[int64]*db.LibraryRoot)
	clientsCache := make(map[string]storage.Client)
	defer func() {
		for _, c := range clientsCache {
			if cl, ok := c.(io.Closer); ok && cl != nil {
				_ = cl.Close()
			}
		}
	}()
	clientErrs := make(map[string]error)

	synced := 0
	for _, itemID := range uniqueIDs {
		if ctx.Err() != nil {
			warnings = append(warnings, fmt.Sprintf("NFO 同步中断 (%d): %v", itemID, ctx.Err()))
			break
		}
		item, err := s.db.GetMediaItem(ctx, itemID)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("读取影片 %d 失败: %v", itemID, err))
			continue
		}
		assets, _ := s.db.ListMediaAssets(ctx, itemID)

		var root *db.LibraryRoot
		if item.RootID > 0 {
			if cached, ok := rootsCache[item.RootID]; ok {
				root = cached
			} else if r, rerr := s.db.GetLibraryRoot(ctx, item.RootID); rerr == nil {
				root = r
				rootsCache[item.RootID] = r
			}
		}

		nfoFileMode := ""
		if configLoaded {
			nfoFileMode = cfg.Artwork.NFOFileMode
		}
		nfoFileName := determineNFOFileName(ctx, s.db, nfoFileMode, item, assets)

		var (
			cloudClient storage.Client
			cloudWarn   string
		)
		if configLoaded {
			rootCfg, _ := rootStorageConfigForNFO(cfg, root)
			cacheKey := strings.ToLower(strings.TrimSpace(rootCfg.Backend)) + "|" + strings.TrimSpace(rootCfg.LocalRoot)
			if c, ok := clientsCache[cacheKey]; ok {
				cloudClient = c
			} else if cerr, failed := clientErrs[cacheKey]; failed {
				if item.TargetDirID != "" {
					cloudWarn = fmt.Sprintf("初始化存储客户端失败 (%s): %v", rootCfg.Backend, cerr)
				}
			} else {
				c, cerr := storageFn(rootCfg)
				if cerr != nil {
					clientErrs[cacheKey] = cerr
					if item.TargetDirID != "" {
						cloudWarn = fmt.Sprintf("初始化存储客户端失败 (%s): %v", rootCfg.Backend, cerr)
					}
				} else {
					clientsCache[cacheKey] = c
					cloudClient = c
				}
			}
			if cloudClient != nil {
				clientScope := db.NormalizeStorageScope(storage.InstanceID(rootCfg, cloudClient))
				itemScope := db.NormalizeStorageScope(item.StorageScope)
				if (itemScope != "" && clientScope != "" && itemScope != clientScope) ||
					(root != nil && db.NormalizeStorageScope(root.StorageScope) != "" && clientScope != "" && db.NormalizeStorageScope(root.StorageScope) != clientScope) {
					cloudClient = nil
					cloudWarn = fmt.Sprintf("影片 %d 存储实例与当前存储不一致，跳过写回远端 NFO", item.ID)
				}
			}
		}

		relDir := relativeDirForNFO(cfg, configLoaded, root, item.CategoryID, item.TargetDir)
		existingRaw, readStopErr := loadExistingNFOBytesForActorSync(ctx, cfg, configLoaded, item, assets, relDir, nfoFileName, cloudClient)
		if readStopErr != nil {
			errMsg := fmt.Sprintf("读取影片 %d (%s) 远端 NFO 中止: %v", item.ID, nfoFileName, readStopErr)
			warnings = append(warnings, errMsg)
			markNFOAssetFailed(ctx, s.db, item, assets, errMsg)
			break
		}
		hadExistingNFO := strings.TrimSpace(item.NFOXML) != "" || len(existingRaw) > 0 || hasPresentOrPendingNFOAsset(assets)

		var thumbByNorm map[string]string
		if mediaActors, aerr := s.db.ListMediaActors(ctx, item.ID); aerr == nil && len(mediaActors) > 0 {
			thumbByNorm = make(map[string]string, len(mediaActors))
			for _, ln := range mediaActors {
				if u := strings.TrimSpace(ln.AvatarURL); u != "" {
					if nk := db.NormalizeActorName(ln.Name); nk != "" {
						if _, exists := thumbByNorm[nk]; !exists {
							thumbByNorm[nk] = u
						}
					}
				}
			}
		}

		var doc *nfo.Document
		if len(existingRaw) > 0 {
			if parsed, perr := nfo.Parse(existingRaw); perr == nil {
				doc = parsed
			}
		}
		if doc != nil {
			doc.Actors = mergeActorListIntoNFO(doc.Actors, item.Actors, thumbByNorm)
		} else {
			doc = mediaItemToNFODoc(item, assets, thumbByNorm)
		}
		if strings.TrimSpace(doc.Title) == "" && strings.TrimSpace(doc.OriginalTitle) == "" {
			continue
		}

		xmlBytes, err := nfo.Render(doc)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("渲染影片 %d NFO 失败: %v", item.ID, err))
			continue
		}
		if err := s.db.UpdateMediaNFOCache(ctx, item.ID, string(xmlBytes)); err != nil {
			warnings = append(warnings, fmt.Sprintf("更新数据库影片 %d NFO 失败: %v", item.ID, err))
			continue
		}

		if !configLoaded {
			synced++
			continue
		}
		art := effectiveArtworkConfigForNFO(cfg, item.CategoryID)
		if !hadExistingNFO && !art.GenerateNFO {
			synced++
			continue
		}
		mode := artworkDeliveryModeForNFO(cfg, root, art)
		localStrmRoot, localStrmRelDir := resolveActorLocalStrm(cfg, item, relDir)
		metaRoot := firstNonEmptyActor(art.MetadataRoot, localStrmRoot)
		deliveryRelDir := relDir
		if mode == config.ArtworkModeLocalStrm || mode == config.ArtworkModeBoth || (mode == config.ArtworkModeMetadataDir && strings.TrimSpace(art.MetadataRoot) == "") {
			deliveryRelDir = localStrmRelDir
		}
		wantLocal := (mode == config.ArtworkModeLocalStrm || mode == config.ArtworkModeBoth) && strings.TrimSpace(localStrmRoot) != "" && deliveryRelDir != ""
		wantMeta := mode == config.ArtworkModeMetadataDir && strings.TrimSpace(metaRoot) != "" && deliveryRelDir != ""
		wantCloud := (mode == config.ArtworkModeCloud || mode == config.ArtworkModeBoth) && strings.TrimSpace(item.TargetDirID) != ""

		if wantCloud && cloudClient == nil && cloudWarn != "" {
			warnings = append(warnings, cloudWarn)
		}
		if !wantLocal && !wantMeta && !wantCloud {
			synced++
			continue
		}
		if !wantLocal && !wantMeta && wantCloud && cloudClient == nil {
			errMsg := firstNonEmptyActor(cloudWarn, fmt.Sprintf("影片 %d (%s) 远端存储不可用", item.ID, nfoFileName))
			markNFOAssetFailed(ctx, s.db, item, assets, errMsg)
			continue
		}

		pacer := storage.NewPacerFromConfig(cfg.Engine, false, nil)
		delivered, delWarns, fatalErr := covSvc.DeliverArtifact(
			ctx,
			localStrmRoot,
			metaRoot,
			mode,
			deliveryRelDir,
			item.TargetDirID,
			nfoFileName,
			xmlBytes,
			string(storage.OverwriteOverwrite),
			cloudClient,
			pacer,
		)
		for _, w := range delWarns {
			warnings = append(warnings, fmt.Sprintf("影片 %d (%s): %s", item.ID, nfoFileName, w))
		}
		if fatalErr != nil {
			errMsg := fmt.Sprintf("写回影片 %d (%s) 失败: %v", item.ID, nfoFileName, fatalErr)
			warnings = append(warnings, errMsg)
			markNFOAssetFailed(ctx, s.db, item, assets, errMsg)
			if isActorNFOSyncStopErr(fatalErr) {
				break
			}
			continue
		}
		if len(delivered) == 0 {
			errMsg := firstNonEmptyActor(strings.Join(delWarns, "; "), cloudWarn, fmt.Sprintf("影片 %d (%s) NFO 未写入任何目标", item.ID, nfoFileName))
			markNFOAssetFailed(ctx, s.db, item, assets, errMsg)
			continue
		}
		postStopErr := updateNFOAssetAfterWrite(ctx, s.db, cfg, art, item, relDir, nfoFileName, xmlBytes, delivered, cloudClient)
		synced++
		if postStopErr != nil {
			warnings = append(warnings, fmt.Sprintf("影片 %d (%s) 写回后回查目录中止: %v", item.ID, nfoFileName, postStopErr))
			break
		}
	}
	return synced, warnings
}

func isActorNFOSyncStopErr(err error) bool {
	if err == nil {
		return false
	}
	var stopErr *storage.StopRunError
	return errors.As(err, &stopErr) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func lookupActorThumbForNFO(name string, thumbMaps []map[string]string) string {
	nk := db.NormalizeActorName(name)
	if nk == "" {
		return ""
	}
	for _, m := range thumbMaps {
		if m == nil {
			continue
		}
		if u := strings.TrimSpace(m[nk]); u != "" {
			return u
		}
	}
	return ""
}

func mergeActorListIntoNFO(existing []nfo.Actor, canonicalNames []string, thumbMaps ...map[string]string) []nfo.Actor {
	byNorm := make(map[string]nfo.Actor, len(existing))
	for _, a := range existing {
		norm := db.NormalizeActorName(a.Name)
		if norm == "" {
			continue
		}
		if _, exists := byNorm[norm]; !exists {
			byNorm[norm] = a
		}
	}
	out := make([]nfo.Actor, 0, len(canonicalNames))
	for i, raw := range canonicalNames {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		entry := nfo.Actor{Name: name, Order: i + 1}
		if prev, ok := byNorm[db.NormalizeActorName(name)]; ok {
			entry.Role = prev.Role
			entry.Thumb = prev.Thumb
		}
		if strings.TrimSpace(entry.Thumb) == "" {
			entry.Thumb = lookupActorThumbForNFO(name, thumbMaps)
		}
		out = append(out, entry)
	}
	return out
}

func mediaItemToNFODoc(it *db.MediaItem, assets []db.MediaAsset, thumbMaps ...map[string]string) *nfo.Document {
	if it == nil {
		return &nfo.Document{}
	}
	doc := &nfo.Document{
		Title:         firstNonEmptyActor(it.TranslatedTitle, it.Title, it.OriginalTitle, it.Number),
		OriginalTitle: firstNonEmptyActor(it.OriginalTitle, it.Title),
		Plot:          firstNonEmptyActor(it.TranslatedSummary, it.Summary, it.OriginalSummary),
		Premiered:     it.ReleaseDate,
		ReleaseDate:   it.ReleaseDate,
		Runtime:       it.Runtime,
		Num:           it.Number,
		ID:            firstNonEmptyActor(it.ProviderID, it.Number),
		Studio:        it.Maker,
		Maker:         it.Maker,
		Label:         it.Label,
		Set:           it.Series,
		Director:      it.Director,
		Genres:        slices.Clone(it.Genres),
		Tags:          cleanUniqueStrings(append(slices.Clone(it.Tags), it.UserTags...)),
	}
	if it.Year > 0 {
		doc.Year = strconv.Itoa(it.Year)
	} else if len(it.ReleaseDate) >= 4 {
		doc.Year = it.ReleaseDate[:4]
	}
	for i, raw := range it.Actors {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		doc.Actors = append(doc.Actors, nfo.Actor{
			Name:  name,
			Thumb: lookupActorThumbForNFO(name, thumbMaps),
			Order: i + 1,
		})
	}
	if it.UserRating > 0 {
		doc.Rating = float64(it.UserRating)
	}
	if it.IngestedAt > 0 {
		doc.DateAdded = time.Unix(it.IngestedAt, 0).Format("2006-01-02 15:04:05")
	}
	for _, a := range assets {
		if !strings.EqualFold(a.Status, "present") {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(a.Kind)) {
		case "poster":
			if doc.Poster == "" {
				doc.Poster = "poster.jpg"
			}
			if doc.Thumb == "" {
				doc.Thumb = "poster.jpg"
			}
		case "thumb":
			doc.Thumb = "thumb.jpg"
		case "fanart":
			if len(doc.Fanart) == 0 {
				doc.Fanart = []string{"fanart.jpg"}
			}
		case "trailer":
			if doc.Trailer == "" {
				doc.Trailer = "trailer.mp4"
			}
		}
	}
	return doc
}

func determineNFOFileName(ctx context.Context, d *db.DB, nfoFileMode string, item *db.MediaItem, assets []db.MediaAsset) string {
	for _, a := range assets {
		if strings.EqualFold(a.Kind, "nfo") && strings.TrimSpace(a.LocalPath) != "" {
			base := path.Base(cleanSlashActor(a.LocalPath))
			if strings.HasSuffix(strings.ToLower(base), ".nfo") {
				return base
			}
		}
	}
	if d != nil && item != nil {
		cnt, err := d.CountOtherMediaItemsInDir(ctx, item.ID, item.TargetDir, item.TargetDirID)
		multiWork := err == nil && cnt > 0
		if multiWork || strings.EqualFold(strings.TrimSpace(nfoFileMode), config.NFOFileModeVideo) {
			primaryName := ""
			if files, ferr := d.ListMediaFiles(ctx, item.ID); ferr == nil {
				var best *db.MediaFile
				for i := range files {
					f := &files[i]
					if (f.Kind != "video" && f.Kind != "strm") || strings.TrimSpace(f.FileName) == "" {
						continue
					}
					if best == nil || (f.Part > 0 && (best.Part == 0 || f.Part < best.Part)) {
						best = f
					}
				}
				if best != nil {
					primaryName = strings.TrimSpace(best.FileName)
				}
			}
			return config.ResolveNFOFileName(config.NFOFileModeVideo, primaryName, firstNonEmptyActor(item.Number, item.OriginalNumber))
		}
	}
	return "movie.nfo"
}

func hasPresentOrPendingNFOAsset(assets []db.MediaAsset) bool {
	for _, a := range assets {
		if strings.EqualFold(a.Kind, "nfo") {
			switch strings.ToLower(strings.TrimSpace(a.Status)) {
			case "present", "partial", "pending_sync", "cached_only":
				return true
			}
		}
	}
	return false
}

func loadExistingNFOBytesForActorSync(
	ctx context.Context,
	cfg config.AppConfig,
	configLoaded bool,
	item *db.MediaItem,
	assets []db.MediaAsset,
	relDir, nfoFileName string,
	cloudClient storage.Client,
) ([]byte, error) {
	if item != nil && strings.TrimSpace(item.NFOXML) != "" {
		return []byte(item.NFOXML), nil
	}
	if configLoaded && relDir != "" {
		art := effectiveArtworkConfigForNFO(cfg, item.CategoryID)
		localStrmRoot, localStrmRelDir := resolveActorLocalStrm(cfg, item, relDir)
		type rootRelCandidate struct {
			root string
			rel  string
		}
		cands := []rootRelCandidate{
			{root: art.MetadataRoot, rel: relDir},
			{root: localStrmRoot, rel: localStrmRelDir},
			{root: cfg.Cover.LocalStrmRoot, rel: relDir},
		}
		for _, c := range cands {
			if strings.TrimSpace(c.root) == "" || strings.TrimSpace(c.rel) == "" {
				continue
			}
			if dir, err := cover.ResolveLocalStrmDir(c.root, c.rel); err == nil {
				if raw, rerr := os.ReadFile(filepath.Join(dir, nfoFileName)); rerr == nil && len(raw) > 0 {
					return raw, nil
				}
			}
		}
	}
	for _, a := range assets {
		if strings.EqualFold(a.Kind, "nfo") && a.Status == "present" && a.LocalPath != "" &&
			(a.SourceURL == "local_strm" || a.SourceURL == "metadata_dir") {
			if raw, err := os.ReadFile(filepath.FromSlash(a.LocalPath)); err == nil && len(raw) > 0 {
				return raw, nil
			}
		}
	}
	if cloudClient != nil && item != nil && item.TargetDirID != "" {
		if acc, ok := cloudClient.(storage.FileAccessClient); ok && acc != nil {
			entries, err := cloudClient.ListDir(ctx, item.TargetDirID)
			if err != nil {
				if isActorNFOSyncStopErr(err) {
					return nil, err
				}
				return nil, nil
			}
			dlOpts := storage.DownloadOptions{
				Cd2HttpBaseURL:   cfg.Cover.Cd2HttpBaseURL,
				LocalMountPrefix: cfg.Cover.LocalMountPrefix,
			}
			for _, e := range entries {
				if !e.IsDir && strings.EqualFold(e.Name, nfoFileName) {
					raw, derr := acc.DownloadBytes(ctx, e.ID, maxActorReadNFOSize, dlOpts)
					if derr != nil {
						if isActorNFOSyncStopErr(derr) {
							return nil, derr
						}
						return nil, nil
					}
					if len(raw) > 0 {
						return raw, nil
					}
				}
			}
		}
	}
	return nil, nil
}

func markNFOAssetFailed(ctx context.Context, d *db.DB, item *db.MediaItem, assets []db.MediaAsset, errMsg string) {
	if d == nil || item == nil {
		return
	}
	asset := db.MediaAsset{
		MediaItemID: item.ID,
		Kind:        "nfo",
		AssetKey:    "nfo",
		Status:      "failed",
		Provider:    item.Provider,
		ErrorMsg:    errMsg,
	}
	for _, a := range assets {
		if strings.EqualFold(a.Kind, "nfo") {
			asset = a
			asset.MediaItemID = item.ID
			asset.Kind = "nfo"
			if strings.TrimSpace(asset.AssetKey) == "" {
				asset.AssetKey = "nfo"
			}
			if strings.TrimSpace(asset.Provider) == "" {
				asset.Provider = item.Provider
			}
			asset.Status = "failed"
			asset.ErrorMsg = errMsg
			break
		}
	}
	_ = d.UpsertMediaAsset(ctx, &asset)
}

func updateNFOAssetAfterWrite(
	ctx context.Context,
	d *db.DB,
	cfg config.AppConfig,
	art config.ArtworkConfig,
	item *db.MediaItem,
	relDir, nfoFileName string,
	xmlBytes []byte,
	delivered []string,
	cloudClient storage.Client,
) error {
	if d == nil || item == nil || len(delivered) == 0 {
		return nil
	}
	fp := fmt.Sprintf("sha256:%x", sha256.Sum256(xmlBytes))
	asset := &db.MediaAsset{
		MediaItemID: item.ID,
		Kind:        "nfo",
		AssetKey:    "nfo",
		Size:        int64(len(xmlBytes)),
		Fingerprint: fp,
		Status:      "present",
		Provider:    item.Provider,
	}
	hasCloud := slices.Contains(delivered, "cloud:"+nfoFileName)
	hasMeta := slices.Contains(delivered, "metadata:"+nfoFileName)
	hasLocal := slices.Contains(delivered, nfoFileName)
	localStrmRoot, localStrmRelDir := resolveActorLocalStrm(cfg, item, relDir)
	var stopErr error
	switch {
	case hasCloud:
		asset.LocalPath = joinSlashActor(item.TargetDir, nfoFileName)
		if hasLocal {
			asset.SourceURL = "both"
		} else {
			asset.SourceURL = "cloud"
		}
		if cloudClient != nil && item.TargetDirID != "" {
			entries, err := cloudClient.ListDir(ctx, item.TargetDirID)
			if err != nil {
				if isActorNFOSyncStopErr(err) {
					stopErr = err
				}
			} else {
				for _, e := range entries {
					if !e.IsDir && e.Name == nfoFileName {
						asset.CloudFileID = e.ID
						asset.Mtime = e.Mtime
						break
					}
				}
			}
		}
	case hasMeta:
		metaRoot := firstNonEmptyActor(art.MetadataRoot, localStrmRoot)
		metaRel := relDir
		if strings.TrimSpace(art.MetadataRoot) == "" {
			metaRel = localStrmRelDir
		}
		if dir, err := cover.ResolveLocalStrmDir(metaRoot, metaRel); err == nil {
			p := filepath.Join(dir, nfoFileName)
			asset.LocalPath = filepath.ToSlash(p)
			asset.SourceURL = "metadata_dir"
			if st, serr := os.Stat(p); serr == nil {
				asset.Mtime = st.ModTime().Unix()
			}
		}
	case hasLocal:
		if dir, err := cover.ResolveLocalStrmDir(localStrmRoot, localStrmRelDir); err == nil {
			p := filepath.Join(dir, nfoFileName)
			asset.LocalPath = filepath.ToSlash(p)
			asset.SourceURL = "local_strm"
			if st, serr := os.Stat(p); serr == nil {
				asset.Mtime = st.ModTime().Unix()
			}
		}
	}
	_ = d.UpsertMediaAsset(ctx, asset)
	return stopErr
}

func resolveActorLocalStrm(cfg config.AppConfig, item *db.MediaItem, relDir string) (string, string) {
	if !cfg.Strm.Enabled {
		return cfg.Cover.LocalStrmRoot, relDir
	}
	root := cfg.EffectiveStrmOutputRoot()
	effRelDir := relDir
	var categoryID, targetDir string
	if item != nil {
		categoryID = item.CategoryID
		targetDir = item.TargetDir
	}
	if resolved, err := strm.ResolveCloudTargetRelDir(cfg, categoryID, targetDir, relDir); err == nil && strings.TrimSpace(resolved) != "" {
		effRelDir = resolved
	}
	return root, effRelDir
}

func effectiveArtworkConfigForNFO(cfg config.AppConfig, categoryID string) config.ArtworkConfig {
	art := cfg.Artwork
	if cat, ok := cfg.CategoryByID(categoryID); ok {
		if cat.NfoEnabled != nil {
			art.GenerateNFO = *cat.NfoEnabled
		}
	}
	return art
}

func artworkDeliveryModeForNFO(cfg config.AppConfig, root *db.LibraryRoot, art config.ArtworkConfig) string {
	mode := strings.ToLower(strings.TrimSpace(art.Mode))
	if mode == "" {
		mode = strings.ToLower(strings.TrimSpace(cfg.Cover.Mode))
	}
	if root != nil && strings.EqualFold(root.Backend, config.BackendLocal) {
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

func rootStorageConfigForNFO(c config.AppConfig, root *db.LibraryRoot) (config.AppConfig, string) {
	ref := ""
	if root != nil {
		c.Backend = root.Backend
		ref = root.RootPath
		if strings.EqualFold(root.Backend, config.BackendLocal) {
			if strings.TrimSpace(c.LocalRoot) == "" || isStandaloneLocalRootForNFO(c.LocalRoot, root.RootPath) {
				c.LocalRoot = root.RootPath
				ref = "/"
			}
		}
	}
	return c, ref
}

func isStandaloneLocalRootForNFO(localRoot, rootPath string) bool {
	rp := strings.TrimSpace(rootPath)
	lr := strings.TrimSpace(localRoot)
	if rp == "" || lr == "" {
		return false
	}
	if isSameOrSubPathActor(rp, lr) {
		return false
	}
	if filepath.VolumeName(rp) != "" {
		return true
	}
	if !filepath.IsAbs(rp) {
		return false
	}
	virtualCandidate := filepath.Join(lr, filepath.FromSlash(strings.TrimPrefix(cleanSlashActor(rp), "/")))
	if st, err := os.Stat(virtualCandidate); err == nil && st.IsDir() {
		return false
	}
	if st, err := os.Stat(rp); err == nil && st.IsDir() {
		return true
	}
	return false
}

func isSameOrSubPathActor(candidate, parent string) bool {
	c, p := cleanSlashActor(candidate), cleanSlashActor(parent)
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

func relativeDirForNFO(cfg config.AppConfig, configLoaded bool, root *db.LibraryRoot, categoryID, target string) string {
	t := cleanSlashActor(target)
	matchPrefix := func(prefix string) (string, bool) {
		p := cleanSlashActor(prefix)
		if p == "" || p == "/" {
			return "", false
		}
		normT, normP := t, p
		if filepath.VolumeName(normT) == "" && filepath.VolumeName(normP) == "" {
			if strings.HasPrefix(normT, "/") != strings.HasPrefix(normP, "/") {
				if !strings.HasPrefix(normT, "/") {
					normT = "/" + normT
				}
				if !strings.HasPrefix(normP, "/") {
					normP = "/" + normP
				}
			}
		}
		if strings.HasPrefix(strings.ToLower(normT), strings.ToLower(normP)+"/") {
			return strings.TrimPrefix(normT[len(normP):], "/"), true
		}
		return "", false
	}
	if configLoaded {
		if libDir := strings.TrimSpace(cfg.CategoryLibraryDir(categoryID)); libDir != "" {
			if rel, ok := matchPrefix(libDir); ok && rel != "" {
				return rel
			}
		}
		var bestRel string
		bestLen := -1
		for _, c := range cfg.Categories {
			if strings.TrimSpace(c.LibraryDir) == "" {
				continue
			}
			if rel, ok := matchPrefix(c.LibraryDir); ok && rel != "" && len(c.LibraryDir) > bestLen {
				bestRel = rel
				bestLen = len(c.LibraryDir)
			}
		}
		if bestRel != "" {
			return bestRel
		}
	}
	if root != nil {
		if rel, ok := matchPrefix(root.RootPath); ok && rel != "" {
			return rel
		}
	}
	if t == "" || t == "/" {
		return ""
	}
	return path.Base(t)
}

func cleanSlashActor(p string) string {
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

func joinSlashActor(base, name string) string {
	b := strings.TrimRight(cleanSlashActor(base), "/")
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

func firstNonEmptyActor(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
