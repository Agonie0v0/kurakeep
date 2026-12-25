package archive

import (
	"sort"
	"strconv"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// VolumeGroup represents a resolved archive or multi-volume archive set.
type VolumeGroup struct {
	Primary  storage.Entry   `json:"primary"`
	Volumes  []storage.Entry `json:"volumes"`
	BaseName string          `json:"base_name"`
}

type orderedVolume struct {
	entry storage.Entry
	order int
}

func entryKey(e storage.Entry) string {
	if strings.TrimSpace(e.ID) != "" {
		return "id:" + e.ID
	}
	return "name:" + strings.ToLower(strings.TrimSpace(e.Name))
}

func collectCandidateFiles(target storage.Entry, siblings []storage.Entry) []storage.Entry {
	out := make([]storage.Entry, 0, len(siblings)+1)
	seen := make(map[string]struct{}, len(siblings)+1)
	add := func(e storage.Entry) {
		if e.IsDir || strings.TrimSpace(e.Name) == "" {
			return
		}
		k := entryKey(e)
		if _, exists := seen[k]; exists {
			return
		}
		seen[k] = struct{}{}
		out = append(out, e)
	}
	add(target)
	for _, s := range siblings {
		add(s)
	}
	return out
}

func sortOrderedVolumes(list []orderedVolume) []storage.Entry {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].order != list[j].order {
			return list[i].order < list[j].order
		}
		return strings.ToLower(list[i].entry.Name) < strings.ToLower(list[j].entry.Name)
	})
	out := make([]storage.Entry, len(list))
	for i, item := range list {
		out[i] = item.entry
	}
	return out
}

// ResolveVolumeGroup identifies all sibling volumes belonging to target's multi-volume family,
// sorts them in volume order, picks the primary entry passed to 7zz, and computes a clean default
// extraction directory name (baseName).
func ResolveVolumeGroup(target storage.Entry, siblings []storage.Entry) (primary storage.Entry, volumes []storage.Entry, baseName string) {
	files := collectCandidateFiles(target, siblings)
	name := strings.TrimSpace(target.Name)
	lower := strings.ToLower(name)

	// 1. RAR .partN.rar family (e.g. a.part1.rar, a.part02.rar)
	if m := reRarPart.FindStringSubmatch(name); len(m) == 3 {
		prefix := m[1]
		prefixKey := strings.ToLower(prefix)
		var matched []orderedVolume
		for _, f := range files {
			if fm := reRarPart.FindStringSubmatch(strings.TrimSpace(f.Name)); len(fm) == 3 && strings.ToLower(fm[1]) == prefixKey {
				num, err := strconv.Atoi(fm[2])
				if err != nil {
					continue
				}
				matched = append(matched, orderedVolume{entry: f, order: num})
			}
		}
		if len(matched) > 0 {
			vols := sortOrderedVolumes(matched)
			return vols[0], vols, cleanBaseName(prefix)
		}
	}

	// 2. Extension + numeric split family (e.g. a.7z.001, a.zip.001, a.rar.001, a.tar.001)
	if m := reExtNumVol.FindStringSubmatch(name); len(m) == 4 {
		prefix := m[1]
		prefixKey := strings.ToLower(prefix)
		extKey := strings.ToLower(m[2])
		var matched []orderedVolume
		for _, f := range files {
			if fm := reExtNumVol.FindStringSubmatch(strings.TrimSpace(f.Name)); len(fm) == 4 &&
				strings.ToLower(fm[1]) == prefixKey && strings.ToLower(fm[2]) == extKey {
				num, err := strconv.Atoi(fm[3])
				if err != nil {
					continue
				}
				matched = append(matched, orderedVolume{entry: f, order: num})
			}
		}
		if len(matched) > 0 {
			vols := sortOrderedVolumes(matched)
			return vols[0], vols, cleanBaseName(prefix)
		}
	}

	// 3. ZIP split family (.zip + .z01/.z02/...) — primary entry is .zip!
	if prefix, ok := matchZipSplitPrefix(name, lower); ok {
		prefixKey := strings.ToLower(prefix)
		var zipEntry *storage.Entry
		var zParts []orderedVolume
		for i := range files {
			f := files[i]
			fn := strings.TrimSpace(f.Name)
			fl := strings.ToLower(fn)
			if strings.HasSuffix(fl, ".zip") && strings.ToLower(fn[:len(fn)-4]) == prefixKey {
				cp := f
				zipEntry = &cp
				continue
			}
			if fm := reZipSplit.FindStringSubmatch(fn); len(fm) == 3 && strings.ToLower(fm[1]) == prefixKey {
				num, err := strconv.Atoi(fm[2])
				if err != nil {
					continue
				}
				zParts = append(zParts, orderedVolume{entry: f, order: num})
			}
		}
		// Only treat as split ZIP when at least one .zNN part exists (otherwise fall through as single .zip).
		if len(zParts) > 0 {
			vols := sortOrderedVolumes(zParts)
			if zipEntry != nil {
				vols = append(vols, *zipEntry)
				return *zipEntry, vols, cleanBaseName(prefix)
			}
			return vols[0], vols, cleanBaseName(prefix)
		}
	}

	// 4. Legacy RAR split family (.rar + .r00/.r01/...) — primary entry is .rar!
	if prefix, ok := matchRarLegacyPrefix(name, lower); ok {
		prefixKey := strings.ToLower(prefix)
		var rarEntry *storage.Entry
		var rParts []orderedVolume
		for i := range files {
			f := files[i]
			fn := strings.TrimSpace(f.Name)
			fl := strings.ToLower(fn)
			if !reRarPart.MatchString(fl) && strings.HasSuffix(fl, ".rar") && strings.ToLower(fn[:len(fn)-4]) == prefixKey {
				cp := f
				rarEntry = &cp
				continue
			}
			if fm := reRarLegacy.FindStringSubmatch(fn); len(fm) == 3 && strings.ToLower(fm[1]) == prefixKey {
				num, err := strconv.Atoi(fm[2])
				if err != nil {
					continue
				}
				rParts = append(rParts, orderedVolume{entry: f, order: num})
			}
		}
		if len(rParts) > 0 {
			rVols := sortOrderedVolumes(rParts)
			if rarEntry != nil {
				vols := make([]storage.Entry, 0, len(rVols)+1)
				vols = append(vols, *rarEntry)
				vols = append(vols, rVols...)
				return *rarEntry, vols, cleanBaseName(prefix)
			}
			return rVols[0], rVols, cleanBaseName(prefix)
		}
	}

	// 5. Generic numeric split family (.001 .. .999)
	if m := reGenericNum.FindStringSubmatch(name); len(m) == 3 {
		if targetNum, err := strconv.Atoi(m[2]); err == nil && targetNum >= 1 && targetNum <= 999 {
			prefix := m[1]
			prefixKey := strings.ToLower(prefix)
			var matched []orderedVolume
			for _, f := range files {
				fn := strings.TrimSpace(f.Name)
				if reExtNumVol.MatchString(fn) {
					continue
				}
				if fm := reGenericNum.FindStringSubmatch(fn); len(fm) == 3 && strings.ToLower(fm[1]) == prefixKey {
					num, err := strconv.Atoi(fm[2])
					if err != nil || num < 1 || num > 999 {
						continue
					}
					matched = append(matched, orderedVolume{entry: f, order: num})
				}
			}
			if len(matched) > 0 {
				vols := sortOrderedVolumes(matched)
				return vols[0], vols, cleanBaseName(prefix)
			}
		}
	}

	// 6. Single archive or forced-archive file (including disguised extensions like .mp4/.jpg).
	return target, []storage.Entry{target}, stripArchiveBaseName(name)
}

func matchZipSplitPrefix(name, lower string) (string, bool) {
	if m := reZipSplit.FindStringSubmatch(name); len(m) == 3 {
		return m[1], true
	}
	if strings.HasSuffix(lower, ".zip") && len(name) > 4 {
		return name[:len(name)-4], true
	}
	return "", false
}

func matchRarLegacyPrefix(name, lower string) (string, bool) {
	if m := reRarLegacy.FindStringSubmatch(name); len(m) == 3 {
		return m[1], true
	}
	if !reRarPart.MatchString(lower) && strings.HasSuffix(lower, ".rar") && len(name) > 4 {
		return name[:len(name)-4], true
	}
	return "", false
}

// GroupArchives groups all archive entries within a single directory into deduplicated VolumeGroups.
func GroupArchives(entries []storage.Entry) []VolumeGroup {
	files := make([]storage.Entry, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir && IsArchiveName(e.Name) {
			files = append(files, e)
		}
	}
	sort.SliceStable(files, func(i, j int) bool {
		return strings.ToLower(files[i].Name) < strings.ToLower(files[j].Name)
	})

	visited := make(map[string]struct{}, len(files))
	groups := make([]VolumeGroup, 0)
	for _, f := range files {
		if _, done := visited[entryKey(f)]; done {
			continue
		}
		primary, vols, baseName := ResolveVolumeGroup(f, files)
		for _, v := range vols {
			visited[entryKey(v)] = struct{}{}
		}
		groups = append(groups, VolumeGroup{
			Primary:  primary,
			Volumes:  vols,
			BaseName: baseName,
		})
	}
	return groups
}
