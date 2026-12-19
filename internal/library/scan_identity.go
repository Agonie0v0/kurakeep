package library

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/nfo"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// A directory mtime rounded to seconds cannot detect removal or renaming of
// an asset in that second. Include the names, ids and file metadata as well.
func listingSignature(d scannedDir) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	_ = enc.Encode(d.files)
	_ = enc.Encode(d.extraArt)
	return fmt.Sprintf("%x", h.Sum(nil))
}

func pendingNFO(assets []db.MediaAsset) bool {
	for _, a := range assets {
		if a.Kind == "nfo" && (a.Status == "pending_sync" || a.Status == "failed" || a.Status == "partial" || a.Status == "cached_only") {
			return true
		}
	}
	return false
}

func pendingNFODifference(ctx context.Context, client storage.Client, cfg config.AppConfig, entry *storage.Entry, item *db.MediaItem) string {
	if entry == nil {
		return "媒体目录中缺少对应文件"
	}
	acc, ok := client.(storage.FileAccessClient)
	if !ok {
		return "当前存储无法读取文件进行比对"
	}
	raw, err := acc.DownloadBytes(ctx, entry.ID, maxScanNFOSize, downloadOptsFromConfig(cfg))
	if err != nil {
		return "读取磁盘文件失败"
	}
	if strings.TrimSpace(string(raw)) == strings.TrimSpace(item.NFOXML) {
		return "磁盘和库内内容一致，仍有投递目标待确认"
	}
	if doc, err := nfo.Parse(raw); err == nil && doc.Title != item.Title {
		return fmt.Sprintf("磁盘标题为「%.120s」，库内标题为「%.120s」", doc.Title, item.Title)
	}
	return "磁盘 XML 与库内编辑内容不同"
}

var (
	isCloudFUSEClientFn = storage.IsCloudFUSEClient
	isCloudFUSEPathFn   = storage.IsCloudFUSEPath
)

func supportsLocalContentHash(client storage.Client) bool {
	if !isLocalStorage(client) {
		return false
	}
	return !isCloudFUSEClientFn(client)
}

func supportsLocalContentHashForConfig(client storage.Client, cfg config.AppConfig) bool {
	if !supportsLocalContentHash(client) {
		return false
	}
	if mountPrefix := strings.TrimSpace(cfg.Cover.LocalMountPrefix); mountPrefix != "" {
		if r, ok := client.(storage.OSPathResolver); ok {
			if rootPath, ok := r.ResolveOSPath("/"); ok && isUnderLocalMountPrefix(rootPath, mountPrefix) {
				return false
			}
		}
	}
	return true
}

func isCloudFUSEEntry(client storage.Client, id string) bool {
	return isCloudFUSEEntryForConfig(client, id, config.AppConfig{})
}

func isCloudFUSEEntryForConfig(client storage.Client, id string, cfg config.AppConfig) bool {
	if client == nil || strings.TrimSpace(id) == "" {
		return false
	}
	r, ok := client.(storage.OSPathResolver)
	if !ok {
		return false
	}
	p, ok := r.ResolveOSPath(id)
	if !ok || strings.TrimSpace(p) == "" {
		return false
	}
	if isCloudFUSEPathFn(p) {
		return true
	}
	if mountPrefix := strings.TrimSpace(cfg.Cover.LocalMountPrefix); mountPrefix != "" {
		if isUnderLocalMountPrefix(p, mountPrefix) {
			return true
		}
	}
	return false
}

func isUnderLocalMountPrefix(targetPath, mountPrefix string) bool {
	mp := strings.TrimSpace(mountPrefix)
	tp := strings.TrimSpace(targetPath)
	if mp == "" || tp == "" {
		return false
	}
	absMount, err := filepath.Abs(mp)
	if err != nil {
		return false
	}
	if realMount, err := filepath.EvalSymlinks(absMount); err == nil && realMount != "" {
		absMount = realMount
	}
	absTarget, err := filepath.Abs(tp)
	if err != nil {
		return false
	}
	if realTarget, err := filepath.EvalSymlinks(absTarget); err == nil && realTarget != "" {
		absTarget = realTarget
	}
	return isPathSameOrUnderOS(absMount, absTarget)
}

func isPathSameOrUnderOS(base, target string) bool {
	b := filepath.Clean(base)
	t := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		b = strings.ToLower(b)
		t = strings.ToLower(t)
	}
	rel, err := filepath.Rel(b, t)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func (s *Service) discoveredAssets(ctx context.Context, cfg config.AppConfig, client storage.Client, d scannedDir, prior []db.MediaAsset, preserveNFO bool, files []db.MediaFile, nfo, poster, thumb, fanart, trailer *storage.Entry) []db.MediaAsset {
	var assets []db.MediaAsset
	byKey := map[string]db.MediaAsset{}
	for _, a := range prior {
		byKey[a.Kind+"/"+a.AssetKey] = a
	}
	canHash := supportsLocalContentHashForConfig(client, cfg) && !isCloudFUSEEntryForConfig(client, d.dirID, cfg)
	record := func(kind, key, dir string, ent *storage.Entry, fp string) {
		lookup := kind + "/" + key
		a := byKey[lookup]
		delete(byKey, lookup)
		if (kind == "nfo" && preserveNFO) || (ent == nil && a.Status != "present" && a.Status != "") {
			return
		}
		a.Kind, a.AssetKey = kind, key
		if ent == nil {
			a.Status = "missing"
		} else {
			a.LocalPath = joinSlash(dir, ent.Name)
			a.CloudFileID = ent.ID
			if fp == "" {
				fp = s.computeFileFingerprint(ctx, client, *ent, canHash)
			}
			a.Size, a.Mtime, a.Fingerprint = ent.Size, ent.Mtime, fp
			a.Status, a.ErrorMsg = "present", ""
		}
		assets = append(assets, a)
	}
	for _, f := range files {
		if f.Kind == "subtitle" {
			record("subtitle", f.FileName, d.dirPath, &storage.Entry{ID: f.StorageFileID, Name: f.FileName, Size: f.Size, Mtime: f.Mtime}, f.Fingerprint)
		}
	}
	record("nfo", "nfo", d.dirPath, nfo, "")
	record("poster", "poster", d.dirPath, poster, "")
	record("thumb", "thumb", d.dirPath, thumb, "")
	record("fanart", "fanart", d.dirPath, fanart, "")
	record("trailer", "trailer", d.dirPath, trailer, "")
	for _, xf := range d.extraArt {
		record("extrafanart", xf.Name, joinSlash(d.dirPath, "extrafanart"), &xf, "")
	}
	for _, a := range byKey {
		if a.Kind == "extrafanart" && a.Status == "present" {
			a.Status = "missing"
			assets = append(assets, a)
		}
	}
	return assets
}

// Preserve user metadata on an external rename only for a one-to-one match
// between a missing work and a new location. Equal names alone never qualify.
func (s *Service) renamedItems(ctx context.Context, cfg config.AppConfig, client storage.Client, scope string, dirs []scannedDir, prior map[int64]db.RootScanItem) (map[string]int64, error) {
	result := make(map[string]int64)
	if !supportsLocalContentHashForConfig(client, cfg) || len(prior) == 0 {
		return result, nil
	}
	type work struct {
		key   string
		files []storage.Entry
	}
	var works []work
	liveKeys := map[string]bool{}
	for _, d := range dirs {
		if s.db != nil && s.db.IsMediaDirLocked(scope, d.dirPath) {
			continue
		}
		var names []string
		entries := map[string]storage.Entry{}
		for _, e := range d.files {
			if isFeatureVideoName(e.Name) {
				names = append(names, e.Name)
				entries[e.Name] = e
			}
		}
		for _, g := range jav.GroupFilesByWork(names) {
			if len(g.Videos) == 0 {
				continue
			}
			w := work{key: db.CanonicalMediaItemKeyForScope(scope, d.dirPath, g.WorkKey)}
			liveKeys[w.key] = true
			for _, vf := range g.Videos {
				w.files = append(w.files, entries[vf.Name])
			}
			works = append(works, w)
		}
	}
	oldKeys := map[string]bool{}
	missing := map[string][]int64{}
	sizes := map[int64]bool{}
	for id, row := range prior {
		oldKeys[row.Key] = true
		if s.db != nil && (s.db.IsMediaItemLocked(id) || s.db.IsMediaDirLocked(scope, row.TargetDir) || (row.Scope != "" && s.db.IsMediaDirLocked(row.Scope, row.TargetDir))) {
			continue
		}
		if liveKeys[row.Key] || row.WeakIdentity || row.Scope != scope {
			continue
		}
		files, err := s.db.ListMediaFiles(ctx, id)
		if err != nil {
			return nil, err
		}
		var hashes []string
		var size int64
		for _, f := range files {
			if f.Kind == "video" || f.Kind == "strm" {
				if !storage.IsContentHash(f.Fingerprint) {
					hashes = nil
					break
				}
				hashes = append(hashes, f.Fingerprint)
				size += f.Size
			}
		}
		if len(hashes) > 0 {
			slices.Sort(hashes)
			sig := strings.Join(hashes, ",")
			missing[sig] = append(missing[sig], id)
			sizes[size] = true
		}
	}
	if len(missing) == 0 {
		return result, nil
	}
	moved := map[string][]string{}
	for _, w := range works {
		if oldKeys[w.key] {
			continue
		}
		var size int64
		for _, f := range w.files {
			size += f.Size
		}
		if !sizes[size] {
			continue
		}
		var hashes []string
		skipWork := false
		for _, f := range w.files {
			if isCloudFUSEEntryForConfig(client, f.ID, cfg) {
				skipWork = true
				break
			}
			fp, err := storage.ComputeFileSHA256(ctx, client, f.ID)
			if err != nil {
				return nil, err
			}
			hashes = append(hashes, fp)
		}
		if skipWork {
			continue
		}
		slices.Sort(hashes)
		sig := strings.Join(hashes, ",")
		moved[sig] = append(moved[sig], w.key)
	}
	for sig, keys := range moved {
		if len(keys) == 1 && len(missing[sig]) == 1 {
			result[keys[0]] = missing[sig][0]
		}
	}
	return result, nil
}

func checkIndexedVideos(prior []db.MediaFile, scanned []db.MediaFile, renamed bool) error {
	byName := make(map[string]db.MediaFile, len(prior))
	for _, f := range prior {
		if f.Kind == "video" || f.Kind == "strm" {
			byName[f.FileName] = f
		}
	}
	added := map[string]int{}
	addedCount := 0
	for _, f := range scanned {
		if f.Kind != "video" && f.Kind != "strm" {
			continue
		}
		old, ok := byName[f.FileName]
		if !ok || renamed {
			addedCount++
			if storage.IsContentHash(f.Fingerprint) {
				added[f.Fingerprint]++
			}
			continue
		}
		delete(byName, f.FileName)
		if (old.Size > 0 && old.Size != f.Size) || (old.Mtime > 0 && old.Mtime != f.Mtime) ||
			(old.StorageFileID != "" && old.StorageFileID != f.StorageFileID) || (storage.IsContentHash(old.Fingerprint) && old.Fingerprint != f.Fingerprint) {
			return fmt.Errorf("%w: %s 与原索引身份不符，请检查文件后重试", ErrIdentityConflict, f.FileName)
		}
	}
	// An external rename candidate was identified before reading the work.
	// Require the same contents again at publication, including repeated parts.
	if renamed && (addedCount == 0 || addedCount != len(byName)) {
		return fmt.Errorf("%w: 目录改名后分段数量发生变化", ErrIdentityConflict)
	}
	if addedCount > 0 {
		for _, old := range byName {
			if added[old.Fingerprint] == 0 {
				return fmt.Errorf("%w: 改名前后无法核对原文件 %s", ErrIdentityConflict, old.FileName)
			}
			added[old.Fingerprint]--
		}
	}
	return nil
}
