package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

// captureInitialLocalCleanableHashes computes SHA-256 hashes for cleanable local files at
// first scan/collection time without mutating storage.Entry fields.
func captureInitialLocalCleanableHashes(ctx context.Context, client storage.Client, cfg config.AppConfig, files []storage.Entry) map[string]string {
	if _, local := client.(storage.OSPathResolver); !local {
		return nil
	}
	hashes := make(map[string]string, len(files))
	minBytes := int64(max(0, cfg.Engine.MinVideoMB)) * 1024 * 1024
	qualVideos := 0
	for _, f := range files {
		if !f.IsDir && cleaner.IsVideo(f.Name) && f.Size >= minBytes {
			qualVideos++
		}
	}
	for _, f := range files {
		if f.IsDir || strings.TrimSpace(f.ID) == "" {
			continue
		}
		if cfg.Engine.ProtectUnknownFiles {
			belowMinNonStrm := minBytes > 0 && f.Size < minBytes && filepathExtLower(f.Name) != ".strm"
			if !belowMinNonStrm && !isKnownJunkFile(f, minBytes) && !jav.ParseSubtitle(f.Name).IsSub && !subtitle.ParseSubtitleFile(f.Name).IsSubtitle {
				continue
			}
		} else if qualVideos == 1 && cleaner.IsVideo(f.Name) && f.Size >= minBytes {
			continue
		}
		if h := contentHashIfCheap(ctx, client, f.ID); h != "" {
			hashes[f.ID] = h
		}
	}
	return hashes
}

func collectWorkItemFiles(
	ctx context.Context,
	client storage.Client,
	item inboxWorkItem,
	reserved map[string]struct{},
) ([]storage.Entry, map[string]string, map[string]string, error) {
	if len(item.groupedFiles) > 0 {
		files := slices.Clone(item.groupedFiles)
		parents := make(map[string]string, len(files))
		if strings.TrimSpace(item.inboxID) != "" {
			for _, f := range files {
				parents[f.ID] = item.inboxID
			}
		}
		return files, parents, nil, nil
	}
	return storage.CollectResourceExcludingWithMeta(ctx, client, item.entry, storage.DefaultMaxCollectDepth, reserved)
}

func unitFileParents(files []storage.Entry, collected map[string]string, fallbackParent string) map[string]string {
	if len(files) == 0 {
		return nil
	}
	out := make(map[string]string, len(files))
	for _, f := range files {
		if f.IsDir || strings.TrimSpace(f.ID) == "" {
			continue
		}
		p := ""
		if collected != nil {
			p = strings.TrimSpace(collected[f.ID])
		}
		if p == "" && strings.HasPrefix(strings.TrimSpace(f.ID), "/") {
			p = path.Dir(strings.TrimSpace(f.ID))
		}
		if p == "" {
			p = strings.TrimSpace(fallbackParent)
		}
		if p != "" {
			out[f.ID] = p
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s offlineTaskSnapshot) skipReasonForItem(backend string, item inboxWorkItem) string {
	if msg := s.skipReason(backend, item); msg != "" {
		return msg
	}
	for _, f := range item.groupedFiles {
		if f.ID == item.entry.ID {
			continue
		}
		sub := item
		sub.entry = f
		if msg := s.skipReason(backend, sub); msg != "" {
			return msg
		}
	}
	return ""
}

// verifyMovedDestination confirms the destination path after a path-based Move, using
// CloudDrive2's ResultFilePaths when provided or checking size/identity at expectedDst.
func verifyMovedDestination(
	ctx context.Context,
	client storage.Client,
	actualDst string,
	expectedDst string,
	src storage.Entry,
) (string, string) {
	if trimmed := strings.TrimSpace(actualDst); trimmed != "" {
		normActual := normalizeReservedID(trimmed, true)
		ent, err := statEntry(ctx, client, normActual)
		if err != nil {
			return "", fmt.Sprintf("服务端返回移动目标路径 %s 但无法核实文件存在，拒绝自动回滚，请人工核对", normActual)
		}
		if ent.IsDir {
			return "", fmt.Sprintf("服务端返回移动目标路径 %s 为目录而非文件，拒绝自动回滚，请人工核对", normActual)
		}
		if src.Size > 0 && ent.Size != src.Size {
			return "", fmt.Sprintf("移动目标 %s 大小 (%d) 与源文件 (%d) 不一致，拒绝自动回滚，请人工核对", normActual, ent.Size, src.Size)
		}
		return normActual, ""
	}

	normExpected := normalizeReservedID(expectedDst, true)
	ent, err := statEntry(ctx, client, normExpected)
	if err != nil {
		return "", fmt.Sprintf("未确认移动后的实际目标路径且 %s 不存在，拒绝自动回滚，请人工核对", normExpected)
	}
	if ent.IsDir {
		return "", fmt.Sprintf("目标位置 %s 为目录而非文件，拒绝自动回滚，请人工核对", normExpected)
	}
	if src.Size > 0 && ent.Size != src.Size {
		return "", fmt.Sprintf("目标位置 %s 文件大小 (%d) 与已移动源文件 (%d) 不一致，疑似重名冲突并已自动改名，拒绝自动回滚以免误移旧文件，请人工核对", normExpected, ent.Size, src.Size)
	}
	if src.Mtime > 0 && ent.Mtime > 0 && ent.Mtime != src.Mtime {
		return "", fmt.Sprintf("目标位置 %s 修改时间 (%d) 与已移动源文件 (%d) 不一致，无法确认是否为本轮移动文件，拒绝自动回滚，请人工核对", normExpected, ent.Mtime, src.Mtime)
	}
	return normExpected, ""
}

func buildUnconfirmedMoveMeta(cfg config.AppConfig, client storage.Client, reason string) string {
	m := runActionMeta{
		StorageInstanceID: storageInstanceID(cfg, client),
		IdentityCaptured:  false,
		UnconfirmedTarget: true,
		UnconfirmedReason: reason,
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

type pendingReservationMatcher struct {
	backend     string
	isPathBased bool
	exactIDs    map[string]struct{}
	exactPaths  map[string]struct{}
	dirIDs      map[string]struct{}
	dirPaths    map[string]struct{}
	allPaths    []string
}

func normReservationPath(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	if !strings.HasPrefix(s, "/") {
		return ""
	}
	cleaned := path.Clean(s)
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

func (e *Engine) newPendingReservationMatcher(
	ctx context.Context,
	client storage.Client,
	cfg config.AppConfig,
	backend string,
	includeAllPending bool,
	includeAmbiguous bool,
) (*pendingReservationMatcher, error) {
	if e == nil || e.db == nil {
		return nil, nil
	}
	reservations, err := e.db.ListPendingReviewReservations(ctx, backend, includeAllPending)
	if err != nil {
		return nil, err
	}
	var allowedAmbiguous map[string]int64
	if !includeAmbiguous {
		allowedAmbiguous, err = e.db.PendingReviewSources(ctx, backend, false)
		if err != nil {
			return nil, err
		}
	}
	curScope := db.NormalizeStorageScope(storageInstanceID(cfg, client))
	m := &pendingReservationMatcher{
		backend:     backend,
		isPathBased: isPathBasedBackend(backend),
		exactIDs:    make(map[string]struct{}),
		exactPaths:  make(map[string]struct{}),
		dirIDs:      make(map[string]struct{}),
		dirPaths:    make(map[string]struct{}),
	}
	seenAll := make(map[string]struct{})
	addPath := func(raw string, isDir bool) {
		p := normReservationPath(raw)
		if p == "" {
			return
		}
		m.exactPaths[p] = struct{}{}
		if isDir {
			m.dirPaths[p] = struct{}{}
		}
		if _, ok := seenAll[p]; !ok {
			seenAll[p] = struct{}{}
			m.allPaths = append(m.allPaths, p)
		}
	}
	for _, res := range reservations {
		if res.StorageScope != "" && curScope != "" && res.StorageScope != curScope {
			continue
		}
		sid := normalizeSourceID(backend, res.SourceID)
		if !includeAmbiguous && !includeAllPending {
			if allowedAmbiguous[sid] == 0 {
				continue
			}
		}
		if sid != "" {
			m.exactIDs[sid] = struct{}{}
			if res.IsDir {
				m.dirIDs[sid] = struct{}{}
			}
			addPath(sid, res.IsDir)
		}
		addPath(res.PlanSourcePath, res.IsDir)
		for _, fid := range res.FileIDs {
			nfid := normalizeSourceID(backend, fid)
			if nfid != "" {
				m.exactIDs[nfid] = struct{}{}
				addPath(nfid, false)
			}
		}
		for _, fp := range res.FilePaths {
			addPath(fp, false)
		}
	}
	return m, nil
}

func (m *pendingReservationMatcher) isDirectlyReserved(entryID, displayPath string, isDir bool) bool {
	if m == nil {
		return false
	}
	normID := normalizeSourceID(m.backend, entryID)
	if normID != "" {
		if _, ok := m.exactIDs[normID]; ok {
			return true
		}
		if m.isPathBased {
			if p := normReservationPath(normID); p != "" {
				if _, ok := m.exactPaths[p]; ok {
					return true
				}
				for d := range m.dirPaths {
					if d != "/" && (p == d || strings.HasPrefix(p, d+"/")) {
						return true
					}
				}
			}
		}
		for d := range m.dirIDs {
			if d == normID || (m.isPathBased && d != "/" && strings.HasPrefix(normID, d+"/")) {
				return true
			}
		}
	}
	if dp := normReservationPath(displayPath); dp != "" {
		if _, ok := m.exactPaths[dp]; ok {
			return true
		}
		for d := range m.dirPaths {
			if d != "/" && (dp == d || strings.HasPrefix(dp, d+"/")) {
				return true
			}
		}
	}
	_ = isDir
	return false
}

func (m *pendingReservationMatcher) hasDescendantUnder(entryID, displayPath string) bool {
	if m == nil || len(m.allPaths) == 0 {
		return false
	}
	var prefixes []string
	if m.isPathBased {
		if p := normReservationPath(entryID); p != "" && p != "/" {
			prefixes = append(prefixes, p+"/")
		}
	}
	if dp := normReservationPath(displayPath); dp != "" && dp != "/" {
		pref := dp + "/"
		if !slices.Contains(prefixes, pref) {
			prefixes = append(prefixes, pref)
		}
	}
	for _, pref := range prefixes {
		for _, rp := range m.allPaths {
			if strings.HasPrefix(rp, pref) {
				return true
			}
		}
	}
	return false
}

func (m *pendingReservationMatcher) isUnitReserved(inboxRef string, unit splitWorkUnit) bool {
	if m == nil {
		return false
	}
	if m.isDirectlyReserved(unit.entry.ID, joinDisplayPath(inboxRef, unit.entry.Name), unit.entry.IsDir) {
		return true
	}
	for _, f := range unit.files {
		if m.isDirectlyReserved(f.ID, joinDisplayPath(inboxRef, f.Name), f.IsDir) {
			return true
		}
	}
	return false
}

func (m *pendingReservationMatcher) isEntryFullyReserved(
	ctx context.Context,
	client storage.Client,
	cfg config.AppConfig,
	routeHint string,
	article *articleSource,
	inboxID string,
	inboxRef string,
	entry storage.Entry,
	reserved map[string]struct{},
) bool {
	if m == nil {
		return false
	}
	disp := joinDisplayPath(inboxRef, entry.Name)
	if m.isDirectlyReserved(entry.ID, disp, entry.IsDir) {
		return true
	}
	if !entry.IsDir || !m.hasDescendantUnder(entry.ID, disp) {
		return false
	}
	if client == nil {
		return false
	}
	files, fileParents, fileRelDirs, err := storage.CollectResourceExcludingWithMeta(ctx, client, entry, storage.DefaultMaxCollectDepth, reserved)
	if err != nil || len(files) == 0 {
		return false
	}
	units, _ := splitWorkUnitsIfMultiWork(ctx, client, inboxWorkItem{
		entry:     entry,
		inboxRef:  inboxRef,
		inboxID:   inboxID,
		routeHint: routeHint,
		article:   article,
	}, files, fileParents, fileRelDirs, cfg)
	for _, u := range units {
		if !m.isUnitReserved(inboxRef, u) {
			return false
		}
	}
	return true
}

type groupedDirWorkItem struct {
	item        inboxWorkItem
	maxEntryIdx int
}

// groupDirectoryEntries groups sibling top-level non-dir multi-part files of the same work/version
// (plus matching subtitles) into single work units while preserving entry ordering.
func groupDirectoryEntries(
	entries []storage.Entry,
	cfg config.AppConfig,
	backend string,
	inboxRef string,
	inboxID string,
	fallbackRoute string,
	article *articleSource,
) []groupedDirWorkItem {
	if len(entries) == 0 {
		return nil
	}
	minBytes := int64(max(0, cfg.Engine.MinVideoMB)) * 1024 * 1024
	type idxEntry struct {
		idx   int
		entry storage.Entry
	}
	pathToIdxEntry := make(map[string]idxEntry, len(entries))
	var paths []string
	for i, e := range entries {
		if e.IsDir {
			continue
		}
		isQualVid := cleaner.IsVideo(e.Name) && e.Size >= minBytes
		isSub := article == nil && jav.ParseSubtitle(e.Name).IsSub
		if !isQualVid && !isSub {
			continue
		}
		p := e.ID + "/" + e.Name
		pathToIdxEntry[p] = idxEntry{idx: i, entry: e}
		paths = append(paths, p)
	}

	type fileGroup struct {
		primary      storage.Entry
		groupedFiles []storage.Entry
		memberIdxs   []int
		maxEntryIdx  int
		maxMtime     int64
		groupTitle   string
	}
	idxToGroup := make(map[int]*fileGroup)

	if len(paths) >= 2 {
		groups := jav.GroupFilesByWork(paths)
		for _, g := range groups {
			if len(g.Videos) == 0 {
				continue
			}
			// Partition videos in the work group by quality/version tier so distinct versions stay independent.
			tierOrder := make([]string, 0, 2)
			byTier := make(map[string][]jav.WorkFile)
			for _, v := range g.Videos {
				tier := strings.ToUpper(strings.TrimSpace(cleaner.ParseQualityFromNames(v.Name, "").Tier))
				if _, exists := byTier[tier]; !exists {
					tierOrder = append(tierOrder, tier)
				}
				byTier[tier] = append(byTier[tier], v)
			}

			var workSubgroups []*fileGroup
			var subgroupTiers []string
			for _, tier := range tierOrder {
				vg := byTier[tier]
				if len(vg) == 1 {
					ie, ok := pathToIdxEntry[vg[0].Path]
					if !ok {
						continue
					}
					fg := &fileGroup{
						primary:      ie.entry,
						groupedFiles: []storage.Entry{ie.entry},
						memberIdxs:   []int{ie.idx},
						maxEntryIdx:  ie.idx,
						maxMtime:     ie.entry.Mtime,
					}
					workSubgroups = append(workSubgroups, fg)
					subgroupTiers = append(subgroupTiers, tier)
					continue
				}

				// Multi-video tier: group distinct parts (e.g. CD1 + CD2) into one work unit.
				names := make([]string, len(vg))
				for k, v := range vg {
					names[k] = v.Name
				}
				partMap := jav.DetectFolderParts(names)
				type partEntry struct {
					part int
					ie   idxEntry
				}
				var withPart []partEntry
				seenPart := make(map[int]bool)
				for _, v := range vg {
					ie, ok := pathToIdxEntry[v.Path]
					if !ok {
						continue
					}
					p := partMap[v.Name]
					if p <= 0 {
						p = v.Part
					}
					if p <= 0 && !g.IsJAV {
						if si := cleaner.ParseSerialVideoWithOptions(v.Name, cfg.Words, cfg.Words.NormalizeSimplified); si.IsSerial && si.Order > 0 {
							p = si.Order
						}
					}
					if p > 0 && !seenPart[p] {
						seenPart[p] = true
						withPart = append(withPart, partEntry{part: p, ie: ie})
					}
				}
				if len(withPart) >= 2 {
					sort.SliceStable(withPart, func(a, b int) bool {
						if withPart[a].part != withPart[b].part {
							return withPart[a].part < withPart[b].part
						}
						return withPart[a].ie.entry.Name < withPart[b].ie.entry.Name
					})
					fg := &fileGroup{
						primary:      withPart[0].ie.entry,
						groupedFiles: make([]storage.Entry, 0, len(withPart)),
						memberIdxs:   make([]int, 0, len(withPart)),
					}
					for _, pe := range withPart {
						fg.groupedFiles = append(fg.groupedFiles, pe.ie.entry)
						fg.memberIdxs = append(fg.memberIdxs, pe.ie.idx)
						if pe.ie.idx > fg.maxEntryIdx {
							fg.maxEntryIdx = pe.ie.idx
						}
						if pe.ie.entry.Mtime > fg.maxMtime {
							fg.maxMtime = pe.ie.entry.Mtime
						}
					}
					workSubgroups = append(workSubgroups, fg)
					subgroupTiers = append(subgroupTiers, tier)
				}
			}

			// Attach matching subtitles cleanly without duplicating a subtitle across multiple versions.
			if len(workSubgroups) > 0 && len(g.Subtitles) > 0 {
				for _, sub := range g.Subtitles {
					ie, ok := pathToIdxEntry[sub.Path]
					if !ok {
						continue
					}
					targetFG := workSubgroups[0]
					if len(workSubgroups) > 1 {
						subTier := strings.ToUpper(strings.TrimSpace(cleaner.ParseQualityFromNames(sub.Name, "").Tier))
						matched := false
						if subTier != "" {
							for k, t := range subgroupTiers {
								if t == subTier {
									targetFG = workSubgroups[k]
									matched = true
									break
								}
							}
						}
						if !matched {
							for _, fg := range workSubgroups {
								if len(fg.groupedFiles) > 1 {
									targetFG = fg
									break
								}
							}
						}
					}
					targetFG.groupedFiles = append(targetFG.groupedFiles, ie.entry)
					targetFG.memberIdxs = append(targetFG.memberIdxs, ie.idx)
					if ie.idx > targetFG.maxEntryIdx {
						targetFG.maxEntryIdx = ie.idx
					}
					if ie.entry.Mtime > targetFG.maxMtime {
						targetFG.maxMtime = ie.entry.Mtime
					}
				}
			}

			for _, fg := range workSubgroups {
				if len(fg.groupedFiles) < 2 {
					continue
				}
				for _, mIdx := range fg.memberIdxs {
					idxToGroup[mIdx] = fg
				}
			}
		}
	}

	// Clean-pipeline loose-file grouping (inbox root):
	//   1) >=2 non-JAV videos sharing the same core keyword (differing in trailing hash/serial/part)
	//      -> grouped into one work unit titled by that keyword (numbered 01, 02... inside).
	//   2) >=2 pure random-hash/no-keyword videos -> grouped into one work unit titled by the parent
	//      inbox directory name (fallback: category name), numbered 01, 02... inside.
	if article == nil {
		isCleanRoute := func(route string) (config.CategoryConfig, bool) {
			r := strings.ToLower(strings.TrimSpace(route))
			if r == "" || r == "mixed" {
				return config.CategoryConfig{}, false
			}
			cat, ok := cfg.CategoryByID(r)
			if !ok {
				return config.CategoryConfig{}, false
			}
			return cat, strings.EqualFold(strings.TrimSpace(cat.Pipeline), config.PipelineClean)
		}

		parentDirTitleForClean := func(cat config.CategoryConfig) string {
			normRef := normalizeDisplaySlash(inboxRef)
			if strings.HasPrefix(normRef, "/") {
				if base := strings.TrimSpace(path.Base(normRef)); base != "" && base != "/" && base != "." {
					cleaned := cleaner.CleanTitleWithOptions(base, cfg.Jav.MaxTitleLen, cfg.Words, cleaner.CleanOptions{
						NormalizeSimplified: cfg.Words.NormalizeSimplified,
					})
					if cleaned != "" {
						return cleaned
					}
					return base
				}
			}
			if name := strings.TrimSpace(cat.Name); name != "" {
				return name
			}
			return strings.TrimSpace(cat.ID)
		}

		type looseVideoInfo struct {
			idx          int
			entry        storage.Entry
			route        string
			cat          config.CategoryConfig
			groupKey     string
			groupTitle   string
			hadTrail     bool
			hasKW        bool
			isSerial     bool
			attachedSubs []idxEntry
		}
		isSingleVideoGroup := func(fg *fileGroup) (videoCount int, subs []idxEntry) {
			if fg == nil {
				return 0, nil
			}
			for _, mIdx := range fg.memberIdxs {
				me := entries[mIdx]
				if cleaner.IsVideo(me.Name) && me.Size >= minBytes {
					videoCount++
				} else if jav.ParseSubtitle(me.Name).IsSub || subtitle.ParseSubtitleFile(me.Name).IsSubtitle {
					subs = append(subs, idxEntry{idx: mIdx, entry: me})
				}
			}
			return videoCount, subs
		}
		var looseClean []looseVideoInfo
		var ungroupedSubs []idxEntry
		for i, e := range entries {
			if e.IsDir {
				continue
			}
			existingFG := idxToGroup[i]
			if cleaner.IsVideo(e.Name) && e.Size >= minBytes {
				var preSubs []idxEntry
				if existingFG != nil {
					vc, subs := isSingleVideoGroup(existingFG)
					if vc != 1 {
						// Already part of a multi-part video group (e.g. CD1+CD2): keep intact.
						continue
					}
					preSubs = subs
				}
				effRoute := resolveEffectiveRoute(cfg, backend, e.ID, fallbackRoute)
				cat, ok := isCleanRoute(effRoute)
				if !ok || jav.ParseName(e.Name).IsJAV {
					continue
				}
				si := cleaner.ParseSerialVideoWithOptions(e.Name, cfg.Words, cfg.Words.NormalizeSimplified)
				hasKW := cleaner.HasMeaningfulKeyword(e.Name, cfg.Words, cfg.Words.NormalizeSimplified)
				cleanOpts := cleaner.CleanOptions{
					NormalizeSimplified: cfg.Words.NormalizeSimplified,
				}
				gKey, gTitle, hadTrail := cleaner.ExtractGroupKeyword(e.Name, cfg.Words, cleanOpts)
				if ep := cleaner.ExtractSeriesEpisode(e.Name, cfg.Words, cleanOpts); ep.IsSeries && ep.SeriesKey != "" && ep.SeriesTitle != "" &&
					!isCleanLibraryMergeStopword(ep.SeriesTitle, cfg.Words, cfg.Words.NormalizeSimplified) {
					gKey = ep.SeriesKey
					gTitle = ep.SeriesTitle
					hadTrail = true
				}
				looseClean = append(looseClean, looseVideoInfo{
					idx:          i,
					entry:        e,
					route:        effRoute,
					cat:          cat,
					groupKey:     gKey,
					groupTitle:   gTitle,
					hadTrail:     hadTrail,
					hasKW:        hasKW,
					isSerial:     si.IsSerial,
					attachedSubs: preSubs,
				})
			} else if existingFG == nil && (jav.ParseSubtitle(e.Name).IsSub || subtitle.ParseSubtitleFile(e.Name).IsSubtitle) {
				ungroupedSubs = append(ungroupedSubs, idxEntry{idx: i, entry: e})
			}
		}

		if len(looseClean) >= 2 {
			byRouteAndKey := make(map[string][]looseVideoInfo)
			var keyOrder []string
			noKWByRoute := make(map[string][]looseVideoInfo)
			var noKWRouteOrder []string

			for _, lv := range looseClean {
				if lv.groupKey != "" {
					rk := lv.route + "\x00" + lv.groupKey
					if _, exists := byRouteAndKey[rk]; !exists {
						keyOrder = append(keyOrder, rk)
					}
					byRouteAndKey[rk] = append(byRouteAndKey[rk], lv)
				} else if !lv.hasKW {
					if _, exists := noKWByRoute[lv.route]; !exists {
						noKWRouteOrder = append(noKWRouteOrder, lv.route)
					}
					noKWByRoute[lv.route] = append(noKWByRoute[lv.route], lv)
				}
			}

			var newCleanGroups []*fileGroup
			makeCleanFileGroup := func(members []looseVideoInfo, title string) *fileGroup {
				sort.SliceStable(members, func(a, b int) bool {
					return naturalNameLess(members[a].entry.Name, members[b].entry.Name)
				})
				fg := &fileGroup{
					primary:      members[0].entry,
					groupedFiles: make([]storage.Entry, 0, len(members)),
					memberIdxs:   make([]int, 0, len(members)),
					groupTitle:   title,
				}
				seenIdx := make(map[int]bool, len(members)*2)
				addMember := func(idx int, ent storage.Entry) {
					if seenIdx[idx] {
						return
					}
					seenIdx[idx] = true
					fg.groupedFiles = append(fg.groupedFiles, ent)
					fg.memberIdxs = append(fg.memberIdxs, idx)
					if idx > fg.maxEntryIdx {
						fg.maxEntryIdx = idx
					}
					if ent.Mtime > fg.maxMtime {
						fg.maxMtime = ent.Mtime
					}
				}
				for _, m := range members {
					addMember(m.idx, m.entry)
				}
				for _, m := range members {
					for _, sub := range m.attachedSubs {
						addMember(sub.idx, sub.entry)
					}
				}
				for _, mIdx := range fg.memberIdxs {
					idxToGroup[mIdx] = fg
				}
				return fg
			}

			// 1. Similar-title loose videos (>=2 sharing groupKey, at least one with trailing suffix
			// so identical-stem format duplicates like "影片.mp4"+"影片.mkv" stay separate for dedup checks).
			for _, rk := range keyOrder {
				members := byRouteAndKey[rk]
				if len(members) < 2 {
					continue
				}
				anyTrail := false
				distinctStems := make(map[string]struct{}, len(members))
				title := ""
				for _, m := range members {
					if m.hadTrail {
						anyTrail = true
					}
					ext := filepathExtLower(m.entry.Name)
					distinctStems[strings.ToLower(strings.TrimSuffix(m.entry.Name, ext))] = struct{}{}
					if title == "" && m.groupTitle != "" {
						title = m.groupTitle
					}
				}
				if !anyTrail || len(distinctStems) < 2 {
					continue
				}
				newCleanGroups = append(newCleanGroups, makeCleanFileGroup(members, title))
			}

			// 2. Pure random-hash / no-keyword loose videos (>=2 in same clean route).
			for _, rt := range noKWRouteOrder {
				members := noKWByRoute[rt]
				if len(members) < 2 {
					continue
				}
				title := parentDirTitleForClean(members[0].cat)
				newCleanGroups = append(newCleanGroups, makeCleanFileGroup(members, title))
			}

			// Attach matching loose subtitles to newly created clean groups.
			if len(newCleanGroups) > 0 && len(ungroupedSubs) > 0 {
				stemToGroup := make(map[string]*fileGroup)
				for _, fg := range newCleanGroups {
					for _, vf := range fg.groupedFiles {
						ext := filepathExtLower(vf.Name)
						st := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(vf.Name, ext)))
						if st != "" {
							stemToGroup[st] = fg
						}
					}
				}
				for _, subIE := range ungroupedSubs {
					if idxToGroup[subIE.idx] != nil {
						continue
					}
					subInfo := subtitle.ParseSubtitleFile(subIE.entry.Name)
					ext := filepathExtLower(subIE.entry.Name)
					rawStem := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(subIE.entry.Name, ext)))
					targetFG := stemToGroup[strings.ToLower(strings.TrimSpace(subInfo.Stem))]
					if targetFG == nil && rawStem != "" {
						targetFG = stemToGroup[rawStem]
					}
					if targetFG == nil {
						continue
					}
					targetFG.groupedFiles = append(targetFG.groupedFiles, subIE.entry)
					targetFG.memberIdxs = append(targetFG.memberIdxs, subIE.idx)
					idxToGroup[subIE.idx] = targetFG
					if subIE.idx > targetFG.maxEntryIdx {
						targetFG.maxEntryIdx = subIE.idx
					}
					if subIE.entry.Mtime > targetFG.maxMtime {
						targetFG.maxMtime = subIE.entry.Mtime
					}
				}
			}
		}
	}

	emittedGroups := make(map[*fileGroup]bool)
	out := make([]groupedDirWorkItem, 0, len(entries))
	for i, e := range entries {
		if fg := idxToGroup[i]; fg != nil {
			if emittedGroups[fg] {
				continue
			}
			emittedGroups[fg] = true
			primary := fg.primary
			if fg.maxMtime > primary.Mtime {
				primary.Mtime = fg.maxMtime
			}
			effectiveRoute := resolveEffectiveRoute(cfg, backend, primary.ID, fallbackRoute)
			out = append(out, groupedDirWorkItem{
				item: inboxWorkItem{
					entry:        primary,
					inboxRef:     inboxRef,
					inboxID:      inboxID,
					routeHint:    effectiveRoute,
					article:      article,
					groupedFiles: fg.groupedFiles,
					groupTitle:   fg.groupTitle,
				},
				maxEntryIdx: fg.maxEntryIdx,
			})
			continue
		}
		effectiveRoute := resolveEffectiveRoute(cfg, backend, e.ID, fallbackRoute)
		out = append(out, groupedDirWorkItem{
			item: inboxWorkItem{
				entry:     e,
				inboxRef:  inboxRef,
				inboxID:   inboxID,
				routeHint: effectiveRoute,
				article:   article,
			},
			maxEntryIdx: i,
		})
	}
	return out
}
