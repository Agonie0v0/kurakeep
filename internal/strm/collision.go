package strm

import (
	"hash/fnv"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

const targetLockSlots = 64

var targetPathLocks [targetLockSlots]sync.Mutex

func normalizeTargetLockKey(targetPath string) string {
	trimmed := strings.TrimSpace(targetPath)
	if trimmed == "" {
		return ""
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		trimmed = abs
	}
	cleaned := filepath.ToSlash(filepath.Clean(trimmed))
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(cleaned)
	}
	return cleaned
}

func lockTargetPath(targetPath string) func() {
	key := normalizeTargetLockKey(targetPath)
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	slot := &targetPathLocks[h.Sum64()%targetLockSlots]
	slot.Lock()
	var once sync.Once
	return func() {
		once.Do(slot.Unlock)
	}
}

// VideoCandidate represents a candidate video file competing for a target .strm file path.
type VideoCandidate struct {
	CategoryID     string
	CloudTargetDir string
	RelDir         string
	CloudFilePath  string
	FileID         string
	PickCode       string
	FileName       string
	Size           int64
	Mtime          int64
	Backend        string
	LocalDir       string
	TargetStrmPath string
}

// CollisionSkip records a candidate video skipped because another candidate won the same .strm target path.
type CollisionSkip struct {
	TargetStrmPath string
	Winner         VideoCandidate
	Skipped        VideoCandidate
	Reason         string
}

// ResolveStrmCollisions deduplicates candidates targeting the same .strm file path.
// For each collision group, it deterministically selects the single winner by:
// Mtime newest > Size largest > FileName lexicographically smallest.
func ResolveStrmCollisions(candidates []VideoCandidate) (winners []VideoCandidate, skipped []CollisionSkip) {
	if len(candidates) == 0 {
		return nil, nil
	}

	order := make([]string, 0, len(candidates))
	groups := make(map[string][]VideoCandidate, len(candidates))
	for _, cand := range candidates {
		targetPath := strings.TrimSpace(cand.TargetStrmPath)
		if targetPath == "" {
			if strmName := StrmFileNameForVideo(cand.FileName); strmName != "" && strings.TrimSpace(cand.LocalDir) != "" {
				targetPath = filepath.Join(cand.LocalDir, strmName)
				cand.TargetStrmPath = targetPath
			}
		}
		key := collisionGroupKey(cand, targetPath)
		if _, exists := groups[key]; !exists {
			order = append(order, key)
		}
		groups[key] = append(groups[key], cand)
	}

	winners = make([]VideoCandidate, 0, len(order))
	for _, key := range order {
		group := groups[key]
		if len(group) == 1 {
			winners = append(winners, group[0])
			continue
		}
		sorted := make([]VideoCandidate, len(group))
		copy(sorted, group)
		sort.SliceStable(sorted, func(i, j int) bool {
			return candidateBeats(sorted[i], sorted[j])
		})
		win := sorted[0]
		winners = append(winners, win)
		for _, loser := range sorted[1:] {
			skipped = append(skipped, CollisionSkip{
				TargetStrmPath: win.TargetStrmPath,
				Winner:         win,
				Skipped:        loser,
				Reason:         "同名不同后缀视频碰撞，保留最新/最大文件: " + win.FileName,
			})
		}
	}
	return winners, skipped
}

func collisionGroupKey(cand VideoCandidate, targetPath string) string {
	if targetPath != "" {
		return strings.ToLower(filepath.ToSlash(filepath.Clean(targetPath)))
	}
	return strings.ToLower(cand.CloudFilePath + "\x00" + cand.FileID + "\x00" + cand.FileName)
}

func candidateBeats(a, b VideoCandidate) bool {
	if a.Mtime != b.Mtime {
		return a.Mtime > b.Mtime
	}
	if a.Size != b.Size {
		return a.Size > b.Size
	}
	if cmp := strings.Compare(strings.ToLower(a.FileName), strings.ToLower(b.FileName)); cmp != 0 {
		return cmp < 0
	}
	if cmp := strings.Compare(a.FileName, b.FileName); cmp != 0 {
		return cmp < 0
	}
	if cmp := strings.Compare(a.FileID, b.FileID); cmp != 0 {
		return cmp < 0
	}
	return a.CloudFilePath < b.CloudFilePath
}
