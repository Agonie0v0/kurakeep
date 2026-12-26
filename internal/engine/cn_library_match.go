package engine

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"golang.org/x/text/unicode/norm"
)

var cleanPrefixStopwords = map[string]struct{}{
	// Generic collection / media words
	"合集": {}, "合辑": {}, "特辑": {}, "特典": {}, "花絮": {}, "短片": {}, "视频": {},
	"影片": {}, "资源": {}, "全集": {}, "作品": {}, "作品集": {}, "系列": {}, "正片": {},
	"精选": {}, "推荐": {}, "精品": {}, "福利": {}, "番外": {}, "预告": {}, "预览": {},
	"片段": {}, "剪辑": {}, "直播": {}, "录屏": {}, "回放": {}, "私信": {}, "下载": {},
	"未命名": {}, "未命名合集": {}, "未命名视频": {}, "新增作品": {},
	// Generic adjectives / promo / source tags that must never become shared merge folders
	"最新": {}, "原版": {}, "极品": {}, "真实": {}, "清纯": {}, "国产": {}, "高清": {},
	"超清": {}, "原创": {}, "自拍": {}, "流出": {}, "新作": {}, "新片": {}, "首发": {},
	"独家": {}, "重磅": {}, "女神": {}, "反差": {}, "推特": {}, "网红": {}, "绝美": {},
	"顶级": {}, "性感": {}, "可爱": {}, "高颜值": {}, "颜值": {}, "完整": {}, "完整版": {},
	"无水印": {}, "原画": {}, "蓝光": {}, "免费": {}, "会员": {}, "内部": {}, "私拍": {},
	"定制": {}, "极品女神": {}, "清纯女神": {},
	// ASCII generic words
	"video": {}, "videos": {}, "clip": {}, "clips": {}, "bonus": {}, "extra": {},
	"extras": {}, "special": {}, "misc": {}, "other": {}, "new": {}, "hot": {},
	"top": {}, "best": {}, "full": {}, "raw": {}, "original": {}, "official": {},
	"onlyfans": {}, "vlog": {},
}

var (
	// Matches an explicit episode marker at the start of a stripped remainder (e.g. "V85", "V77瑜伽...", "EP02", "第3集").
	leadingExplicitEpisodeRe = regexp.MustCompile(`(?i)^(?:(?:ep|part|vol|no|cd|disc|p|v)\s*(\d{1,3})|第\s*(\d{1,3})\s*(?:集|部|段|期|节|话|辑|篇|p))`)
	// Leading domain@ / URL noise stripped before checking raw brand-prefix boundaries.
	brandLeadURLRe       = regexp.MustCompile(`(?i)^\s*https?://[^\s@＠]+(?:\s*[@＠])?\s*`)
	brandLeadDomainAtRe  = regexp.MustCompile(`(?i)^\s*(?:www\.)?[a-z0-9][a-z0-9.\-]{0,40}\.[a-z]{2,10}\s*[@＠]\s*`)
	brandLeadAtTagRe     = regexp.MustCompile(`(?i)^\s*[a-z0-9][a-z0-9._\-]{1,30}\s*[@＠]\s*`)
	brandLeadBracketRe   = regexp.MustCompile(`^\s*[【\[「『（(｟{]([^】\]」』）)｠}]+)[】\]」』）)｠}]\s*`)
	brandLeadAdHintRe    = regexp.MustCompile(`(?i)(?:永久地址|最新地址|发布页|最新域名|防走失|防屏蔽|论坛|社区|98堂|色花堂|\.(?:com|net|org|cc|la|xyz|vip|top|me|tv|cn|info|site|online|club|live|pro|app|io))`)
)

func normalizeLibraryFolderKey(s string, normSimp bool) string {
	text := norm.NFKC.String(strings.TrimSpace(s))
	if text == "" {
		return ""
	}
	if normSimp {
		text = cleaner.ToSimplified(text)
	}
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

func isCleanLibraryMergeStopword(name string, words config.WordsConfig, normSimp bool) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || isWeakCNSubdirName(trimmed, words, normSimp) {
		return true
	}
	key := normalizeLibraryFolderKey(trimmed, normSimp)
	if key == "" || !isSpecificSeriesKey(key) || isGenericSeriesStopword(key) {
		return true
	}
	if _, stop := cleanPrefixStopwords[key]; stop {
		return true
	}
	return false
}

func isLegacySingleEpisodeDir(dirName string, words config.WordsConfig, cleanOpts cleaner.CleanOptions) bool {
	ep := cleaner.ExtractSeriesEpisode(dirName, words, cleanOpts)
	return ep.IsSeries && strings.TrimSpace(ep.SubtitleTitle) == ""
}

func isPrefixBoundarySepRune(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '-', '_', '.', '·', '•', ':', '：', '—', '–', '|', '/', '\\',
		'(', ')', '（', '）', '[', ']', '【', '】', '「', '」', '『', '』', '《', '》', '{', '}',
		',', '，', '、', ';', '；', '~', '～', '+', '＋':
		return true
	default:
		return false
	}
}

func parseLeadingExplicitEpisode(s string) (order int, rest string, ok bool) {
	loc := leadingExplicitEpisodeRe.FindStringSubmatchIndex(s)
	if loc == nil {
		return 0, s, false
	}
	end := loc[1]
	if end < len(s) {
		// Reject 4+ digit numbers (e.g. V2024) or decimal versions (e.g. v2.1).
		if s[end] >= '0' && s[end] <= '9' {
			return 0, s, false
		}
		if s[end] == '.' && end+1 < len(s) && s[end+1] >= '0' && s[end+1] <= '9' {
			return 0, s, false
		}
	}
	numStr := ""
	if loc[2] >= 0 && loc[3] > loc[2] {
		numStr = s[loc[2]:loc[3]]
	} else if loc[4] >= 0 && loc[5] > loc[4] {
		numStr = s[loc[4]:loc[5]]
	}
	n, err := strconv.Atoi(numStr)
	if err != nil || n < 1 || n > 999 {
		return 0, s, false
	}
	return n, strings.TrimLeftFunc(s[end:], isPrefixBoundarySepRune), true
}

// matchFolderPrefixAndStrip checks whether text equals folderName (exact=true) or starts with
// folderName followed immediately by a delimiter/bracket or an explicit episode marker (sepOrEp=true).
// Matching is case-, width-, punctuation-, and Traditional/Simplified-insensitive.
func matchFolderPrefixAndStrip(text string, folderName string, normSimp bool) (rest string, sepOrEp bool, exact bool) {
	normText := norm.NFKC.String(strings.TrimSpace(text))
	normFolder := norm.NFKC.String(strings.TrimSpace(folderName))
	if normText == "" || normFolder == "" {
		return "", false, false
	}
	if normSimp {
		normText = cleaner.ToSimplified(normText)
		normFolder = cleaner.ToSimplified(normFolder)
	}

	folderRunes := make([]rune, 0, len(normFolder))
	for _, r := range normFolder {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			folderRunes = append(folderRunes, unicode.ToLower(r))
		}
	}
	if len(folderRunes) == 0 {
		return "", false, false
	}

	textRunes := []rune(normText)
	ti := 0
	for ti < len(textRunes) && !(unicode.IsLetter(textRunes[ti]) || unicode.IsDigit(textRunes[ti])) {
		ti++
	}
	if ti >= len(textRunes) {
		return "", false, false
	}

	fi := 0
	lastMatchedIdx := -1
	for fi < len(folderRunes) && ti < len(textRunes) {
		r := textRunes[ti]
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if unicode.ToLower(r) != folderRunes[fi] {
				return "", false, false
			}
			lastMatchedIdx = ti
			fi++
			ti++
			continue
		}
		if isPrefixBoundarySepRune(r) {
			ti++
			continue
		}
		return "", false, false
	}
	if fi < len(folderRunes) || lastMatchedIdx < 0 {
		return "", false, false
	}

	tailRunes := textRunes[lastMatchedIdx+1:]
	hasTailAlnum := false
	for _, r := range tailRunes {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			hasTailAlnum = true
			break
		}
	}
	if !hasTailAlnum {
		return "", true, true
	}

	nextRune := tailRunes[0]
	if isPrefixBoundarySepRune(nextRune) {
		trimmed := strings.TrimLeftFunc(string(tailRunes), isPrefixBoundarySepRune)
		return trimmed, true, false
	}

	// No separator: allow attached explicit episode markers (e.g. "丝足玩家V85", "丝足玩家第3集")
	// when the folder does not end with an ASCII letter that could merge into a single English word.
	lastMatched := folderRunes[len(folderRunes)-1]
	tailStr := string(tailRunes)
	if !isASCIILatinOrDigit(lastMatched) {
		if _, _, ok := parseLeadingExplicitEpisode(tailStr); ok {
			return tailStr, true, false
		}
	}
	return "", false, false
}

func stripRawBrandLeadNoise(raw string, words config.WordsConfig, normSimp bool) string {
	ext := filepathExtLower(raw)
	s := strings.TrimSuffix(strings.TrimSpace(raw), ext)
	s = norm.NFKC.String(s)
	if normSimp {
		s = cleaner.ToSimplified(s)
	}
	for i := 0; i < 4; i++ {
		prev := s
		s = brandLeadURLRe.ReplaceAllString(s, "")
		s = brandLeadDomainAtRe.ReplaceAllString(s, "")
		s = brandLeadAtTagRe.ReplaceAllString(s, "")
		if m := brandLeadBracketRe.FindStringSubmatch(s); len(m) == 2 {
			inner := strings.TrimSpace(m[1])
			if inner == "" || brandLeadAdHintRe.MatchString(inner) || isBracketAdHint(inner, words, normSimp) {
				s = strings.TrimSpace(s[len(m[0]):])
			}
		}
		s = strings.TrimSpace(s)
		if s == prev {
			break
		}
	}
	return s
}

func isBracketAdHint(inner string, words config.WordsConfig, normSimp bool) bool {
	lo := strings.ToLower(inner)
	for _, h := range words.BracketHints {
		t := strings.TrimSpace(h)
		if normSimp && t != "" {
			t = cleaner.ToSimplified(t)
		}
		if t != "" && strings.Contains(lo, strings.ToLower(t)) {
			return true
		}
	}
	for _, a := range words.AdWords {
		t := strings.TrimSpace(a)
		if normSimp && t != "" {
			t = cleaner.ToSimplified(t)
		}
		if t != "" && strings.EqualFold(lo, strings.ToLower(t)) {
			return true
		}
	}
	return false
}

func extractLeadingBrandCluster(rawName string, words config.WordsConfig, cleanOpts cleaner.CleanOptions) (key string, title string, ok bool) {
	cleaned := cleaner.CleanTitleWithOptions(rawName, 120, words, cleanOpts)
	fields := strings.Fields(cleaned)
	if len(fields) < 2 {
		return "", "", false
	}
	lead := strings.TrimSpace(fields[0])
	if lead == "" || isCleanLibraryMergeStopword(lead, words, cleanOpts.NormalizeSimplified) {
		return "", "", false
	}
	rest := strings.TrimSpace(strings.Join(fields[1:], " "))
	if !cleaner.HasMeaningfulKeyword(rest, words, cleanOpts.NormalizeSimplified) {
		return "", "", false
	}
	// Verify that lead actually starts the raw filename (after stripping ad domains/ad brackets)
	// and is followed by a delimiter or bracket rather than being created by deleting middle words.
	rawProbe := stripRawBrandLeadNoise(rawName, words, cleanOpts.NormalizeSimplified)
	if _, sepOrEp, exact := matchFolderPrefixAndStrip(rawProbe, lead, cleanOpts.NormalizeSimplified); !sepOrEp || exact {
		return "", "", false
	}
	k := normalizeLibraryFolderKey(lead, cleanOpts.NormalizeSimplified)
	if k == "" {
		return "", "", false
	}
	return k, lead, true
}

type libDirCandidate struct {
	id         string
	name       string
	normKey    string
	isLegacyEp bool
	canPrefix  bool
}

// cleanTargetMatcher caches existing target-library folders and files (lazy, at most 1 ListDir
// per library root / matched existing folder), preclusters loose filenames within the same batch,
// and coordinates collision-free filenames for shared clean-pipeline folders.
type cleanTargetMatcher struct {
	mu      sync.Mutex
	client  storage.Client
	cfg     config.AppConfig
	aliases []cleaner.TitleAlias

	libDirsLoaded map[string]bool
	libDirs       map[string][]libDirCandidate

	folderFilesLoaded map[string]bool
	existingFiles     map[string]map[string]struct{} // key: libKey + "\x00" + folderKey
	batchUsedFiles    map[string]map[string]struct{} // key: libKey + "\x00" + folderKey

	batchClusters map[string]string            // normKey -> displayTitle
	plannedDirs   map[string]map[string]string // libKey -> normKey -> displayTitle
}

func newCleanTargetMatcher(client storage.Client, cfg config.AppConfig, aliases []cleaner.TitleAlias) *cleanTargetMatcher {
	return &cleanTargetMatcher{
		client:            client,
		cfg:               cfg,
		aliases:           aliases,
		libDirsLoaded:     make(map[string]bool),
		libDirs:           make(map[string][]libDirCandidate),
		folderFilesLoaded: make(map[string]bool),
		existingFiles:     make(map[string]map[string]struct{}),
		batchUsedFiles:    make(map[string]map[string]struct{}),
		batchClusters:     make(map[string]string),
		plannedDirs:       make(map[string]map[string]string),
	}
}

func (m *cleanTargetMatcher) cleanOptions() cleaner.CleanOptions {
	return cleaner.CleanOptions{
		NormalizeSimplified: m.cfg.Words.NormalizeSimplified,
		Aliases:             m.aliases,
	}
}

func normalizeMatcherLibKey(libRef string) string {
	s := strings.ReplaceAll(strings.TrimSpace(libRef), `\`, "/")
	return strings.TrimRight(s, "/")
}

// Precluster analyzes loose filenames in the current batch and registers shared series/group/brand
// folders before individual items are planned, preventing duplicate folder creation within a batch.
func (m *cleanTargetMatcher) Precluster(names []string) {
	if m == nil || len(names) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	normSimp := m.cfg.Words.NormalizeSimplified
	cleanOpts := m.cleanOptions()

	type clusterAcc struct {
		title    string
		stems    map[string]struct{}
		anyTrail bool
	}
	groupAccs := make(map[string]*clusterAcc)
	brandAccs := make(map[string]*clusterAcc)

	recordCluster := func(normKey, displayTitle string) {
		if normKey == "" || displayTitle == "" {
			return
		}
		if _, exists := m.batchClusters[normKey]; !exists {
			m.batchClusters[normKey] = displayTitle
		}
	}

	for _, raw := range names {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || !cleaner.IsVideo(trimmed) {
			continue
		}
		ext := filepathExtLower(trimmed)
		stemKey := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(trimmed, ext)))
		if stemKey == "" {
			continue
		}

		// 1. Explicit series episodes (e.g. 丝足玩家V86.mp4) register their series immediately.
		ep := cleaner.ExtractSeriesEpisode(trimmed, m.cfg.Words, cleanOpts)
		if ep.IsSeries && ep.SeriesTitle != "" && !isCleanLibraryMergeStopword(ep.SeriesTitle, m.cfg.Words, normSimp) {
			normKey := normalizeLibraryFolderKey(ep.SeriesTitle, normSimp)
			recordCluster(normKey, ep.SeriesTitle)
		}

		// 2. Group keywords with >=2 distinct stems and at least one trailing suffix (e.g. 温泉旅行_a1b2 + 温泉旅行_c3d4).
		if gKey, gTitle, hadTrail := cleaner.ExtractGroupKeyword(trimmed, m.cfg.Words, cleanOpts); gKey != "" && gTitle != "" && !isCleanLibraryMergeStopword(gTitle, m.cfg.Words, normSimp) {
			nk := normalizeLibraryFolderKey(gTitle, normSimp)
			if nk != "" {
				acc := groupAccs[nk]
				if acc == nil {
					acc = &clusterAcc{title: gTitle, stems: make(map[string]struct{})}
					groupAccs[nk] = acc
				}
				acc.stems[stemKey] = struct{}{}
				if hadTrail {
					acc.anyTrail = true
				}
			}
		}

		// 3. Shared leading brand/creator token across >=2 distinct stems (e.g. 糖心Vlog【萌宅卡】... + 糖心Vlog【梓怡学妹】...).
		if bKey, bTitle, ok := extractLeadingBrandCluster(trimmed, m.cfg.Words, cleanOpts); ok {
			acc := brandAccs[bKey]
			if acc == nil {
				acc = &clusterAcc{title: bTitle, stems: make(map[string]struct{})}
				brandAccs[bKey] = acc
			}
			acc.stems[stemKey] = struct{}{}
		}
	}

	for nk, acc := range groupAccs {
		if len(acc.stems) >= 2 && acc.anyTrail {
			recordCluster(nk, acc.title)
		}
	}
	for nk, acc := range brandAccs {
		if len(acc.stems) >= 2 {
			recordCluster(nk, acc.title)
		}
	}
}

func (m *cleanTargetMatcher) ensureLibDirsLoadedLocked(ctx context.Context, libRef string) []libDirCandidate {
	libKey := normalizeMatcherLibKey(libRef)
	if libKey == "" || m.client == nil {
		return nil
	}
	if m.libDirsLoaded[libKey] {
		return m.libDirs[libKey]
	}
	m.libDirsLoaded[libKey] = true

	dirID, err := m.client.ResolveDir(ctx, libRef)
	if err != nil || strings.TrimSpace(dirID) == "" {
		return nil
	}
	entries, err := m.client.ListDir(ctx, dirID)
	if err != nil {
		return nil
	}

	normSimp := m.cfg.Words.NormalizeSimplified
	cleanOpts := m.cleanOptions()
	cands := make([]libDirCandidate, 0, len(entries))
	for _, ent := range entries {
		if !ent.IsDir {
			continue
		}
		name := strings.TrimSpace(ent.Name)
		if name == "" {
			continue
		}
		nk := normalizeLibraryFolderKey(name, normSimp)
		if nk == "" {
			continue
		}
		legacyEp := isLegacySingleEpisodeDir(name, m.cfg.Words, cleanOpts)
		canPrefix := !legacyEp && !isCleanLibraryMergeStopword(name, m.cfg.Words, normSimp)
		cands = append(cands, libDirCandidate{
			id:         ent.ID,
			name:       name,
			normKey:    nk,
			isLegacyEp: legacyEp,
			canPrefix:  canPrefix,
		})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		ri, rj := len([]rune(cands[i].normKey)), len([]rune(cands[j].normKey))
		if ri != rj {
			return ri > rj
		}
		return naturalNameLess(cands[i].name, cands[j].name)
	})
	m.libDirs[libKey] = cands
	return cands
}

func (m *cleanTargetMatcher) ensureFolderFilesLoadedLocked(ctx context.Context, libRef string, folderNormKey string) map[string]struct{} {
	libKey := normalizeMatcherLibKey(libRef)
	cacheKey := libKey + "\x00" + folderNormKey
	if m.folderFilesLoaded[cacheKey] {
		return m.existingFiles[cacheKey]
	}
	m.folderFilesLoaded[cacheKey] = true

	if m.client == nil || libKey == "" || folderNormKey == "" {
		return nil
	}
	dirs := m.ensureLibDirsLoadedLocked(ctx, libRef)
	var targetDirID string
	for _, d := range dirs {
		if !d.isLegacyEp && d.normKey == folderNormKey {
			targetDirID = d.id
			break
		}
	}
	if targetDirID == "" {
		return nil
	}
	entries, err := m.client.ListDir(ctx, targetDirID)
	if err != nil {
		return nil
	}
	files := make(map[string]struct{}, len(entries))
	for _, ent := range entries {
		if ent.IsDir {
			continue
		}
		if name := strings.ToLower(strings.TrimSpace(ent.Name)); name != "" {
			files[name] = struct{}{}
		}
	}
	m.existingFiles[cacheKey] = files
	return files
}

func (m *cleanTargetMatcher) batchUsedSetLocked(libRef string, folderNormKey string) map[string]struct{} {
	cacheKey := normalizeMatcherLibKey(libRef) + "\x00" + folderNormKey
	s := m.batchUsedFiles[cacheKey]
	if s == nil {
		s = make(map[string]struct{})
		m.batchUsedFiles[cacheKey] = s
	}
	return s
}

func (m *cleanTargetMatcher) reserveExplicitFileNameLocked(libRef string, folderNormKey string, desired string) string {
	batchUsed := m.batchUsedSetLocked(libRef, folderNormKey)
	chosen := deduplicateFileName(desired, batchUsed)
	batchUsed[strings.ToLower(chosen)] = struct{}{}
	return chosen
}

func (m *cleanTargetMatcher) reserveNextSerialFileNameLocked(ctx context.Context, libRef string, folderNormKey string, ext string) string {
	existing := m.ensureFolderFilesLoadedLocked(ctx, libRef, folderNormKey)
	batchUsed := m.batchUsedSetLocked(libRef, folderNormKey)

	isOccupied := func(name string) bool {
		lo := strings.ToLower(name)
		if _, ok := batchUsed[lo]; ok {
			return true
		}
		if existing != nil {
			if _, ok := existing[lo]; ok {
				return true
			}
		}
		return false
	}

	for n := 1; n < 10000; n++ {
		cand := fmt.Sprintf("%02d%s", n, ext)
		if !isOccupied(cand) {
			batchUsed[strings.ToLower(cand)] = struct{}{}
			return cand
		}
	}
	fallback := "01" + ext
	batchUsed[strings.ToLower(fallback)] = struct{}{}
	return fallback
}

// ReserveDirectFileName reserves a collision-free filename directly inside targetDirRef,
// checking both existing files in targetDirRef (loaded lazily once) and names already planned
// in the current batch.
func (m *cleanTargetMatcher) ReserveDirectFileName(ctx context.Context, targetDirRef string, desiredName string) string {
	desired := strings.TrimSpace(desiredName)
	if desired == "" {
		return desired
	}
	if m == nil {
		return desired
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	const directKey = "__direct__"
	libKey := normalizeMatcherLibKey(targetDirRef)
	cacheKey := libKey + "\x00" + directKey

	var existing map[string]struct{}
	if libKey != "" {
		if !m.folderFilesLoaded[cacheKey] {
			m.folderFilesLoaded[cacheKey] = true
			if m.client != nil {
				if dirID, err := m.client.ResolveDir(ctx, targetDirRef); err == nil && strings.TrimSpace(dirID) != "" {
					if entries, lErr := m.client.ListDir(ctx, dirID); lErr == nil {
						files := make(map[string]struct{}, len(entries))
						for _, ent := range entries {
							if ent.IsDir {
								continue
							}
							if name := strings.ToLower(strings.TrimSpace(ent.Name)); name != "" {
								files[name] = struct{}{}
							}
						}
						m.existingFiles[cacheKey] = files
					}
				}
			}
		}
		existing = m.existingFiles[cacheKey]
	}

	batchUsed := m.batchUsedSetLocked(targetDirRef, directKey)
	occupied := make(map[string]struct{}, len(existing)+len(batchUsed))
	for k := range existing {
		occupied[k] = struct{}{}
	}
	for k := range batchUsed {
		occupied[k] = struct{}{}
	}

	chosen := deduplicateFileName(desired, occupied)
	batchUsed[strings.ToLower(chosen)] = struct{}{}
	return chosen
}

// startsWithDanglingChineseParticle reports whether s begins with a Chinese particle,
// conjunction, or passive/prepositional marker that would produce a headless fragment
// if a leading subject/creator prefix were stripped (e.g. "的...", "与...", "和...", "被...").
// Common lexical words starting with "和" or "向" (e.g. "和服", "和平", "向日葵") are excluded.
func startsWithDanglingChineseParticle(s string) bool {
	trimmed := strings.TrimLeftFunc(strings.TrimSpace(s), isPrefixBoundarySepRune)
	if trimmed == "" {
		return false
	}
	trimmed = cleaner.ToSimplified(norm.NFKC.String(trimmed))
	runes := []rune(trimmed)
	if len(runes) == 0 {
		return false
	}
	switch runes[0] {
	case '的', '与', '跟', '被', '把', '遭', '给', '让', '替', '之':
		return true
	case '向':
		if len(runes) >= 2 {
			switch runes[1] {
			case '日', '往', '阳', '导', '上', '前':
				return false
			}
		}
		return true
	case '和':
		if len(runes) >= 2 {
			switch runes[1] {
			case '服', '平', '尚', '谐', '睦', '蔼', '风', '气', '善', '声', '畅', '顺', '解', '亲', '弦', '室', '式', '果', '牛', '韵':
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (m *cleanTargetMatcher) resolveExistingCanonicalDirLocked(ctx context.Context, libRef string, candidateTitle string, normSimp bool) string {
	nk := normalizeLibraryFolderKey(candidateTitle, normSimp)
	if nk == "" {
		return candidateTitle
	}
	for _, d := range m.ensureLibDirsLoadedLocked(ctx, libRef) {
		if !d.isLegacyEp && d.normKey == nk {
			return d.name
		}
	}
	libKey := normalizeMatcherLibKey(libRef)
	if planned := m.plannedDirs[libKey]; planned != nil {
		if prev, ok := planned[nk]; ok && prev != "" {
			return prev
		}
	}
	return candidateTitle
}

func isSharedExistingFolder(existing map[string]struct{}, folderName string, words config.WordsConfig, normSimp bool) bool {
	if len(existing) == 0 {
		return false
	}
	folderKey := normalizeLibraryFolderKey(folderName, normSimp)
	videoCount := 0
	for name := range existing {
		if !cleaner.IsVideo(name) {
			continue
		}
		videoCount++
		if videoCount >= 2 {
			return true
		}
		if cleaner.ParseSerialVideoWithOptions(name, words, normSimp).IsSerial {
			return true
		}
		ext := filepathExtLower(name)
		stem := strings.TrimSuffix(name, ext)
		if normalizeLibraryFolderKey(stem, normSimp) != folderKey {
			return true
		}
	}
	return false
}

func (m *cleanTargetMatcher) recordPlannedDirLocked(libRef string, title string, normSimp bool) {
	nk := normalizeLibraryFolderKey(title, normSimp)
	if nk == "" || title == "" {
		return
	}
	libKey := normalizeMatcherLibKey(libRef)
	if m.plannedDirs[libKey] == nil {
		m.plannedDirs[libKey] = make(map[string]string)
	}
	if _, exists := m.plannedDirs[libKey][nk]; !exists {
		m.plannedDirs[libKey][nk] = title
	}
}

// ResolveCleanSingleFileTarget determines whether a loose clean-pipeline single file should be
// merged into a shared series folder, an existing library folder, or a preclustered batch folder,
// and computes its collision-free inner video filename.
func (m *cleanTargetMatcher) ResolveCleanSingleFileTarget(
	ctx context.Context,
	libRef string,
	rawName string,
	defaultCleanTitle string,
	maxLen int,
) (folderTitle string, videoTargetName string, matchedShared bool) {
	if m == nil {
		return "", "", false
	}
	ext := filepathExtLower(rawName)
	if ext == "" {
		return "", "", false
	}
	if maxLen <= 0 {
		maxLen = 60
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	normSimp := m.cfg.Words.NormalizeSimplified
	cleanOpts := m.cleanOptions()

	// Priority 1: Explicit series episode detection (e.g. "丝足玩家V86.mp4" -> "丝足玩家"/"86.mp4",
	// "丝足玩家V77瑜伽人妻日常.mp4" -> "丝足玩家"/"瑜伽人妻日常.mp4").
	ep := cleaner.ExtractSeriesEpisode(rawName, m.cfg.Words, cleanOpts)
	if ep.IsSeries && ep.SeriesTitle != "" && !isCleanLibraryMergeStopword(ep.SeriesTitle, m.cfg.Words, normSimp) {
		seriesTitle := sanitizeCNTitle(ep.SeriesTitle, maxLen)
		if seriesTitle != "" {
			finalFolder := m.resolveExistingCanonicalDirLocked(ctx, libRef, seriesTitle, normSimp)
			folderNormKey := normalizeLibraryFolderKey(finalFolder, normSimp)
			m.recordPlannedDirLocked(libRef, finalFolder, normSimp)

			if sub := sanitizeCNTitle(ep.SubtitleTitle, maxLen); sub != "" {
				videoName := m.reserveExplicitFileNameLocked(libRef, folderNormKey, sub+ext)
				return finalFolder, videoName, true
			}
			if ep.EpisodeOrder > 0 && strings.TrimSpace(ep.EpisodeLabel) == "" {
				desired := fmt.Sprintf("%02d%s", ep.EpisodeOrder, ext)
				videoName := m.reserveExplicitFileNameLocked(libRef, folderNormKey, desired)
				return finalFolder, videoName, true
			}
			if lbl := sanitizeCNTitle(ep.EpisodeLabel, maxLen); lbl != "" {
				videoName := m.reserveExplicitFileNameLocked(libRef, folderNormKey, lbl+ext)
				return finalFolder, videoName, true
			}
			videoName := m.reserveNextSerialFileNameLocked(ctx, libRef, folderNormKey, ext)
			return finalFolder, videoName, true
		}
	}

	// Priority 2: Match against existing library folders (first) and preclustered batch folders (second).
	existingDirs := m.ensureLibDirsLoadedLocked(ctx, libRef)
	cleanVideoTitle := cleanCNVideoNameWithAliases(rawName, maxLen+24, m.cfg.Words, m.aliases, false, nil)
	probeTitle := strings.TrimSpace(defaultCleanTitle)
	if probeTitle == "" {
		probeTitle = cleanVideoTitle
	}
	normProbe := normalizeLibraryFolderKey(probeTitle, normSimp)
	normVideo := normalizeLibraryFolderKey(cleanVideoTitle, normSimp)

	// 2a. Exact normalized match against an existing library folder or preclustered batch folder.
	var exactFolder string
	for _, d := range existingDirs {
		if d.isLegacyEp {
			continue
		}
		if (normProbe != "" && d.normKey == normProbe) || (normVideo != "" && d.normKey == normVideo) {
			exactFolder = d.name
			break
		}
	}
	if exactFolder == "" && len(m.batchClusters) > 0 {
		if title, ok := m.batchClusters[normProbe]; ok && title != "" {
			exactFolder = m.resolveExistingCanonicalDirLocked(ctx, libRef, title, normSimp)
		} else if title, ok := m.batchClusters[normVideo]; ok && title != "" {
			exactFolder = m.resolveExistingCanonicalDirLocked(ctx, libRef, title, normSimp)
		}
	}
	if exactFolder != "" {
		folderNormKey := normalizeLibraryFolderKey(exactFolder, normSimp)
		m.recordPlannedDirLocked(libRef, exactFolder, normSimp)
		existing := m.ensureFolderFilesLoadedLocked(ctx, libRef, folderNormKey)
		_, inBatchCluster := m.batchClusters[folderNormKey]
		batchUsed := m.batchUsedSetLocked(libRef, folderNormKey)
		isSharedDir := inBatchCluster || len(batchUsed) > 0 || isSharedExistingFolder(existing, exactFolder, m.cfg.Words, normSimp)
		if isSharedDir {
			videoName := m.reserveNextSerialFileNameLocked(ctx, libRef, folderNormKey, ext)
			return exactFolder, videoName, true
		}
		videoName := m.reserveExplicitFileNameLocked(libRef, folderNormKey, sanitizeCNTitle(exactFolder, maxLen)+ext)
		return exactFolder, videoName, true
	}

	// 2b. Prefix match against existing library folders and preclustered batch folders (longest valid prefix wins).
	type prefixCandidate struct {
		name      string
		normKey   string
		fromLib   bool
		runeCount int
	}
	var prefixCands []prefixCandidate
	seenPrefixKey := make(map[string]struct{}, len(existingDirs)+len(m.batchClusters))
	for _, d := range existingDirs {
		if !d.canPrefix {
			continue
		}
		seenPrefixKey[d.normKey] = struct{}{}
		prefixCands = append(prefixCands, prefixCandidate{
			name:      d.name,
			normKey:   d.normKey,
			fromLib:   true,
			runeCount: len([]rune(d.normKey)),
		})
	}
	for nk, title := range m.batchClusters {
		if _, dup := seenPrefixKey[nk]; dup {
			continue
		}
		if isCleanLibraryMergeStopword(title, m.cfg.Words, normSimp) {
			continue
		}
		seenPrefixKey[nk] = struct{}{}
		prefixCands = append(prefixCands, prefixCandidate{
			name:      m.resolveExistingCanonicalDirLocked(ctx, libRef, title, normSimp),
			normKey:   nk,
			fromLib:   false,
			runeCount: len([]rune(nk)),
		})
	}
	sort.SliceStable(prefixCands, func(i, j int) bool {
		if prefixCands[i].runeCount != prefixCands[j].runeCount {
			return prefixCands[i].runeCount > prefixCands[j].runeCount
		}
		if prefixCands[i].fromLib != prefixCands[j].fromLib {
			return prefixCands[i].fromLib
		}
		return naturalNameLess(prefixCands[i].name, prefixCands[j].name)
	})

	var matchedCand *prefixCandidate
	var matchedRest string
	for i := range prefixCands {
		cand := &prefixCands[i]
		if rest, ok, exact := matchFolderPrefixAndStrip(cleanVideoTitle, cand.name, normSimp); ok && !exact {
			matchedCand = cand
			matchedRest = rest
			break
		}
		if probeTitle != cleanVideoTitle {
			if rest, ok, exact := matchFolderPrefixAndStrip(probeTitle, cand.name, normSimp); ok && !exact {
				matchedCand = cand
				matchedRest = rest
				break
			}
		}
	}

	if matchedCand != nil {
		finalFolder := matchedCand.name
		folderNormKey := matchedCand.normKey
		m.recordPlannedDirLocked(libRef, finalFolder, normSimp)

		epOrder, afterEp, hasEp := parseLeadingExplicitEpisode(matchedRest)
		subCandidate := matchedRest
		if hasEp {
			subCandidate = afterEp
		}

		if subCandidate != "" {
			cleanedSub := sanitizeCNTitle(cleaner.CleanVideoNameWithOptions(subCandidate, maxLen, m.cfg.Words, cleanOpts), maxLen)
			if startsWithDanglingChineseParticle(cleanedSub) {
				fullBase := firstNonEmpty(cleanVideoTitle, probeTitle)
				fullTitle := sanitizeCNTitle(cleaner.CleanVideoNameWithOptions(fullBase, maxLen, m.cfg.Words, cleanOpts), maxLen)
				if fullTitle == "" {
					fullTitle = sanitizeCNTitle(fullBase, maxLen)
				}
				if fullTitle != "" && normalizeLibraryFolderKey(fullTitle, normSimp) != folderNormKey {
					videoName := m.reserveExplicitFileNameLocked(libRef, folderNormKey, fullTitle+ext)
					return finalFolder, videoName, true
				}
			} else if cleanedSub != "" &&
				cleaner.HasMeaningfulKeyword(cleanedSub, m.cfg.Words, normSimp) &&
				normalizeLibraryFolderKey(cleanedSub, normSimp) != folderNormKey {
				videoName := m.reserveExplicitFileNameLocked(libRef, folderNormKey, cleanedSub+ext)
				return finalFolder, videoName, true
			}
		}

		if hasEp && epOrder > 0 {
			desired := fmt.Sprintf("%02d%s", epOrder, ext)
			videoName := m.reserveExplicitFileNameLocked(libRef, folderNormKey, desired)
			return finalFolder, videoName, true
		}
		if si := cleaner.ParseSerialVideoWithOptions(matchedRest+ext, m.cfg.Words, normSimp); si.IsSerial {
			if si.CustomLabel && strings.TrimSpace(si.Label) != "" {
				videoName := m.reserveExplicitFileNameLocked(libRef, folderNormKey, sanitizeCNTitle(si.Label, maxLen)+ext)
				return finalFolder, videoName, true
			}
			if si.Order > 0 {
				desired := fmt.Sprintf("%02d%s", si.Order, ext)
				videoName := m.reserveExplicitFileNameLocked(libRef, folderNormKey, desired)
				return finalFolder, videoName, true
			}
		}

		videoName := m.reserveNextSerialFileNameLocked(ctx, libRef, folderNormKey, ext)
		return finalFolder, videoName, true
	}

	// Not merged into any shared folder; remember this standalone folder name and fall back to default single-file naming.
	if probeTitle != "" {
		m.recordPlannedDirLocked(libRef, probeTitle, normSimp)
	}
	return "", "", false
}
