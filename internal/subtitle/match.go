package subtitle

import (
	"sort"
	"strings"
)

// Pairing 描述一个 (视频, 字幕) 匹配结果。
type Pairing struct {
	Video    string
	Subtitle string
	Score    int
	Reason   string
	Lang     string
	Part     int // 视频的分段号，无则 0
}

type videoEntry struct {
	path string
	dir  string
	stem string
	key  string
	part int
	eff  int // 有效分段：无分段视为 1
}

// Match 在可能包含多部作品的视频/字幕列表中进行配对。
// 规则：WorkKey 相同且分段兼容才配对；绝不跨作品猜测；输出顺序确定。
func Match(videos []string, subs []string) []Pairing {
	byKey := map[string][]videoEntry{}
	seenV := map[string]bool{}
	for _, v := range videos {
		if v == "" || seenV[v] {
			continue
		}
		seenV[v] = true
		key, part, _, _ := analyzeFile(v)
		if key == "" {
			continue
		}
		base := baseName(v)
		stem := base
		if i := strings.LastIndex(base, "."); i > 0 {
			stem = base[:i]
		}
		eff := part
		if eff == 0 {
			eff = 1
		}
		byKey[key] = append(byKey[key], videoEntry{path: v, dir: dirName(v), stem: strings.TrimSpace(stem), key: key, part: part, eff: eff})
	}
	multi := map[string]bool{}
	for k, vs := range byKey {
		parts := map[int]bool{}
		for _, v := range vs {
			parts[v.eff] = true
		}
		multi[k] = len(parts) > 1
	}

	var out []Pairing
	seenS := map[string]bool{}
	for _, s := range subs {
		if s == "" || seenS[s] {
			continue
		}
		seenS[s] = true
		info := ParseSubtitleFile(s)
		if !info.IsSubtitle {
			continue
		}
		key, _, _ := analyzeStem(info.Stem)
		for _, v := range byKey[key] {
			score, reason := 0, ""
			switch {
			case strings.EqualFold(info.Stem, v.stem):
				score, reason = 100, "exact-stem"
			case info.Part > 0:
				if v.eff != info.Part {
					continue
				}
				if v.part == info.Part {
					score, reason = 80, "work+part"
				} else {
					score, reason = 60, "work+part(single)"
				}
			case multi[key]:
				score, reason = 50, "work-all-parts"
			default:
				score, reason = 70, "work"
			}
			if v.dir == dirName(s) {
				score += 5
			}
			out = append(out, Pairing{Video: v.path, Subtitle: s, Score: score, Reason: reason, Lang: info.Lang, Part: v.part})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Video != b.Video {
			return a.Video < b.Video
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return a.Subtitle < b.Subtitle
	})
	return out
}
