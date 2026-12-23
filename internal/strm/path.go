package strm

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

// ResolveOutputRoot resolves the effective STRM output root to an absolute path and
// rejects any overlap or parent/child nesting with LocalRoot or LocalMountPrefix.
func ResolveOutputRoot(cfg config.AppConfig) (string, error) {
	raw := strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
	if raw == "" {
		return "", errors.New("未配置 STRM 输出根目录")
	}
	absOut, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("解析 STRM 输出根目录失败: %w", err)
	}
	absOut = filepath.Clean(absOut)

	checks := []struct {
		label string
		path  string
	}{
		{label: "本地媒体根目录 (local_root)", path: cfg.LocalRoot},
		{label: "本地挂载前缀 (local_mount_prefix)", path: cfg.Cover.LocalMountPrefix},
	}
	for _, chk := range checks {
		other := strings.TrimSpace(chk.path)
		if other == "" {
			continue
		}
		if pathsOverlapOrNested(absOut, other) {
			return "", fmt.Errorf("STRM 输出根目录 %q 不能与%s %q 重叠或互为子目录", absOut, chk.label, other)
		}
	}
	return absOut, nil
}

func pathsOverlapOrNested(a, b string) bool {
	absA, errA := filepath.Abs(strings.TrimSpace(a))
	absB, errB := filepath.Abs(strings.TrimSpace(b))
	if errA != nil || errB != nil {
		return false
	}
	absA = filepath.Clean(absA)
	absB = filepath.Clean(absB)
	if isSameOrSubdir(absA, absB) || isSameOrSubdir(absB, absA) {
		return true
	}
	realA, errRA := filepath.EvalSymlinks(absA)
	realB, errRB := filepath.EvalSymlinks(absB)
	if errRA == nil && errRB == nil {
		realA = filepath.Clean(realA)
		realB = filepath.Clean(realB)
		if isSameOrSubdir(realA, realB) || isSameOrSubdir(realB, realA) {
			return true
		}
	}
	return false
}

func isSameOrSubdir(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func isStrictlyInsideDir(dir, target string) bool {
	rel, err := filepath.Rel(dir, target)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// SafeJoinUnderRoot joins a relative path under root, strictly preventing path traversal,
// absolute/drive escapes, symlink escapes, and writing directly onto root itself.
func SafeJoinUnderRoot(root, rel string) (string, error) {
	trimmedRoot := strings.TrimSpace(root)
	if trimmedRoot == "" {
		return "", errors.New("未配置 STRM 输出根目录")
	}
	absRoot, err := filepath.Abs(trimmedRoot)
	if err != nil {
		return "", fmt.Errorf("解析 STRM 输出根目录失败: %w", err)
	}
	absRoot = filepath.Clean(absRoot)

	cleanRel, err := sanitizeRelSegments(rel)
	if err != nil {
		return "", err
	}

	target := filepath.Join(absRoot, filepath.FromSlash(cleanRel))
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("解析目标路径失败: %w", err)
	}
	absTarget = filepath.Clean(absTarget)

	if !isStrictlyInsideDir(absRoot, absTarget) {
		return "", fmt.Errorf("拒绝写入越界路径: %s", rel)
	}
	if err := ensurePathNotEscapingBySymlink(absRoot, absTarget); err != nil {
		return "", err
	}
	return absTarget, nil
}

func resolvePathUnderRoot(root, targetPath string) (absRoot string, absTarget string, err error) {
	trimmedRoot := strings.TrimSpace(root)
	if trimmedRoot == "" {
		return "", "", errors.New("未配置 STRM 输出根目录")
	}
	absRoot, err = filepath.Abs(trimmedRoot)
	if err != nil {
		return "", "", fmt.Errorf("解析 STRM 输出根目录失败: %w", err)
	}
	absRoot = filepath.Clean(absRoot)

	trimmedTarget := strings.TrimSpace(targetPath)
	if trimmedTarget == "" || strings.ContainsRune(trimmedTarget, 0) {
		return "", "", fmt.Errorf("非法目标路径: %q", targetPath)
	}

	var rel string
	if filepath.IsAbs(trimmedTarget) || filepath.VolumeName(trimmedTarget) != "" {
		candAbs, absErr := filepath.Abs(trimmedTarget)
		if absErr != nil {
			return "", "", fmt.Errorf("解析目标路径失败: %w", absErr)
		}
		candAbs = filepath.Clean(candAbs)
		relCheck, relErr := filepath.Rel(absRoot, candAbs)
		if relErr != nil || relCheck == "." || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) || filepath.IsAbs(relCheck) {
			return "", "", fmt.Errorf("拒绝访问输出根目录之外的路径: %s", targetPath)
		}
		rel = filepath.ToSlash(relCheck)
	} else {
		rel = trimmedTarget
	}

	absTarget, err = SafeJoinUnderRoot(absRoot, rel)
	if err != nil {
		return "", "", err
	}
	return absRoot, absTarget, nil
}

func sanitizeRelSegments(rel string) (string, error) {
	raw := strings.TrimSpace(rel)
	if raw == "" {
		return "", errors.New("相对路径不能为空")
	}
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("非法相对路径: %q", rel)
	}
	if filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
		return "", fmt.Errorf("拒绝使用绝对或跨盘符路径: %s", rel)
	}

	slash := strings.ReplaceAll(raw, `\`, "/")
	parts := strings.Split(slash, "/")
	segs := make([]string, 0, len(parts))
	for _, seg := range parts {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." || strings.Contains(seg, ":") {
			return "", fmt.Errorf("拒绝写入越界路径: %s", rel)
		}
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		return "", fmt.Errorf("相对路径不能指向根目录本身: %q", rel)
	}
	return path.Join(segs...), nil
}

func sanitizeOptionalRelSegments(rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "", nil
	}
	raw := strings.TrimSpace(rel)
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("非法相对路径: %q", rel)
	}
	if filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
		return "", fmt.Errorf("拒绝使用绝对或跨盘符路径: %s", rel)
	}
	slash := strings.ReplaceAll(raw, `\`, "/")
	parts := strings.Split(slash, "/")
	segs := make([]string, 0, len(parts))
	for _, seg := range parts {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." || strings.Contains(seg, ":") {
			return "", fmt.Errorf("拒绝写入越界路径: %s", rel)
		}
		segs = append(segs, seg)
	}
	return path.Join(segs...), nil
}

func ensurePathNotEscapingBySymlink(absRoot, absTarget string) error {
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		// Output root does not exist on disk yet; nothing to resolve.
		return nil
	}
	realRoot = filepath.Clean(realRoot)

	// Walk up from absTarget until an existing path (or absRoot) is reached.
	probe := absTarget
	for {
		if probe == absRoot {
			return nil
		}
		if _, statErr := os.Lstat(probe); statErr == nil {
			realProbe, evalErr := filepath.EvalSymlinks(probe)
			if evalErr != nil {
				// If a leaf symlink is dangling, evaluate its parent directory.
				parent := filepath.Dir(probe)
				if parent != probe && isSameOrSubdir(absRoot, parent) {
					probe = parent
					continue
				}
				return evalErr
			}
			realProbe = filepath.Clean(realProbe)
			if realProbe != realRoot && !isStrictlyInsideDir(realRoot, realProbe) {
				return fmt.Errorf("拒绝访问符号链接越界路径: %s", absTarget)
			}
			return nil
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return nil
		}
		probe = parent
	}
}

// ResolveCloudTargetRelDir resolves the authoritative local STRM relative directory for a
// cloud media directory, matching enabled ExtraSyncDirs first (longest prefix wins against
// category LibraryDir, matching SyncFromStorage) and otherwise delegating to ResolveCategoryRelDir.
func ResolveCloudTargetRelDir(cfg config.AppConfig, categoryID, cloudTargetDir, relDir string) (string, error) {
	normCloud := normalizeCloudPath(cloudTargetDir)
	if normCloud != "" && len(cfg.Strm.ExtraSyncDirs) > 0 {
		var (
			bestCatPrefix   string
			bestExtra       *config.StrmExtraSyncDir
			bestExtraPrefix string
			bestExtraSuffix string
		)
		for _, c := range cfg.Categories {
			if strings.TrimSpace(c.LibraryDir) == "" {
				continue
			}
			normLib := normalizeCloudPath(c.LibraryDir)
			if _, matched := matchCloudPrefix(normCloud, normLib); matched {
				if len(normLib) > len(bestCatPrefix) {
					bestCatPrefix = normLib
				}
			}
		}
		for i := range cfg.Strm.ExtraSyncDirs {
			extra := &cfg.Strm.ExtraSyncDirs[i]
			if !extra.Enabled || strings.TrimSpace(extra.CloudDir) == "" {
				continue
			}
			normExtra := normalizeCloudPath(extra.CloudDir)
			if suffix, matched := matchCloudPrefix(normCloud, normExtra); matched {
				if bestExtra == nil || len(normExtra) > len(bestExtraPrefix) {
					bestExtra = extra
					bestExtraPrefix = normExtra
					bestExtraSuffix = suffix
				}
			}
		}
		if bestExtra != nil && (bestCatPrefix == "" || len(bestExtraPrefix) > len(bestCatPrefix)) {
			sub := strings.TrimSpace(bestExtra.LocalSubdir)
			if sub == "" {
				sub = sanitizeSingleDirSegment(path.Base(bestExtraPrefix))
			}
			cleanSub, err := sanitizeOptionalRelSegments(sub)
			if err != nil {
				return "", err
			}
			cleanSuffix, err := sanitizeOptionalRelSegments(bestExtraSuffix)
			if err != nil {
				return "", err
			}
			switch {
			case cleanSub != "" && cleanSuffix != "":
				return cleanSub + "/" + cleanSuffix, nil
			case cleanSub != "":
				return cleanSub, nil
			case cleanSuffix != "":
				return cleanSuffix, nil
			}
		}
	}
	return ResolveCategoryRelDir(cfg, categoryID, cloudTargetDir, relDir)
}

// CategorySubdirName returns the sanitized local category folder name used by preserve_category layout.
func CategorySubdirName(cfg config.AppConfig, categoryID string) string {
	cat, hasCat := cfg.CategoryByID(categoryID)
	return categorySubdirName(cat, hasCat, categoryID)
}

func matchCategoryCloudSuffix(cfg config.AppConfig, categoryID, normCloud string) (suffix string, cat config.CategoryConfig, hasCat bool, matched bool) {
	cat, hasCat = cfg.CategoryByID(categoryID)
	if normCloud == "" {
		return "", cat, hasCat, false
	}
	if hasCat && strings.TrimSpace(cat.LibraryDir) != "" {
		if s, ok := matchCloudPrefix(normCloud, cat.LibraryDir); ok {
			return s, cat, true, true
		}
	}
	var (
		bestCat    config.CategoryConfig
		bestPrefix string
		bestSuffix string
		found      bool
	)
	for _, c := range cfg.Categories {
		if strings.TrimSpace(c.LibraryDir) == "" {
			continue
		}
		normLib := normalizeCloudPath(c.LibraryDir)
		if s, ok := matchCloudPrefix(normCloud, normLib); ok {
			if !found || len(normLib) > len(bestPrefix) {
				bestCat = c
				bestPrefix = normLib
				bestSuffix = s
				found = true
			}
		}
	}
	if found {
		return bestSuffix, bestCat, true, true
	}
	return "", cat, hasCat, false
}

// ResolveCategoryRelDir computes the relative local STRM directory according to cfg.Strm.LayoutMode.
func ResolveCategoryRelDir(cfg config.AppConfig, categoryID, cloudTargetDir, relDir string) (string, error) {
	normRel, err := sanitizeOptionalRelSegments(relDir)
	if err != nil {
		return "", err
	}
	normCloud := normalizeCloudPath(cloudTargetDir)

	mode := strings.ToLower(strings.TrimSpace(cfg.Strm.LayoutMode))
	if mode == "" {
		mode = config.StrmLayoutPreserveCategory
	}

	switch mode {
	case config.StrmLayoutFlatLegacy:
		if suffix, _, _, matched := matchCategoryCloudSuffix(cfg, categoryID, normCloud); matched && suffix != "" {
			cleanSuffix, sErr := sanitizeOptionalRelSegments(suffix)
			if sErr != nil {
				return "", sErr
			}
			if cleanSuffix != "" {
				if normRel != "" && strings.HasPrefix(strings.ToLower(normRel), strings.ToLower(cleanSuffix)+"/") {
					return normRel, nil
				}
				return cleanSuffix, nil
			}
		}
		if normRel != "" {
			return normRel, nil
		}
		return "", nil

	case config.StrmLayoutPrefixMap:
		if mapped, ok, mapErr := resolvePrefixMapRelDir(cfg.Strm.PrefixRules, normCloud, normRel); mapErr != nil {
			return "", mapErr
		} else if ok {
			return mapped, nil
		}
		return resolvePreserveCategoryRelDir(cfg, categoryID, normCloud, normRel)

	case config.StrmLayoutPreserveCategory:
		return resolvePreserveCategoryRelDir(cfg, categoryID, normCloud, normRel)

	default:
		return resolvePreserveCategoryRelDir(cfg, categoryID, normCloud, normRel)
	}
}

func resolvePreserveCategoryRelDir(cfg config.AppConfig, categoryID, normCloud, normRel string) (string, error) {
	suffix, cat, hasCat, matched := matchCategoryCloudSuffix(cfg, categoryID, normCloud)
	effectiveRel := normRel
	if matched && suffix != "" {
		cleaned, err := sanitizeOptionalRelSegments(suffix)
		if err != nil {
			return "", err
		}
		// Authoritatively prefer the full suffix derived from cloudTargetDir against Category.LibraryDir
		// so truncated relDir values (e.g. path.Base when root_id=0) or ancestor-prefixed relDir values
		// never misplace files into a flat or doubled directory.
		if cleaned != "" && !strings.HasPrefix(strings.ToLower(normRel), strings.ToLower(cleaned)+"/") {
			effectiveRel = cleaned
		}
	}

	catSubdir := categorySubdirName(cat, hasCat, categoryID)
	if catSubdir == "" {
		return effectiveRel, nil
	}
	if effectiveRel == "" {
		return catSubdir, nil
	}
	firstSeg, _, _ := strings.Cut(effectiveRel, "/")
	if strings.EqualFold(firstSeg, catSubdir) {
		return effectiveRel, nil
	}
	return catSubdir + "/" + effectiveRel, nil
}

func categorySubdirName(cat config.CategoryConfig, hasCat bool, categoryID string) string {
	candidates := make([]string, 0, 3)
	if hasCat {
		if lib := normalizeCloudPath(cat.LibraryDir); lib != "" && lib != "/" {
			base := strings.TrimSpace(path.Base(lib))
			if base != "" && base != "/" && base != "." && base != ".." {
				candidates = append(candidates, base)
			}
		}
		if name := strings.TrimSpace(cat.Name); name != "" {
			candidates = append(candidates, name)
		}
	}
	if id := strings.TrimSpace(categoryID); id != "" {
		candidates = append(candidates, id)
	}
	for _, raw := range candidates {
		cleaned := sanitizeSingleDirSegment(raw)
		if cleaned != "" {
			return cleaned
		}
	}
	return ""
}

func sanitizeSingleDirSegment(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "." || s == ".." {
		return ""
	}
	s = strings.NewReplacer("/", "_", `\`, "_", ":", "_", "\x00", "").Replace(s)
	s = strings.TrimSpace(s)
	if s == "" || s == "." || s == ".." {
		return ""
	}
	return s
}

func resolvePrefixMapRelDir(rules []config.StrmPrefixRule, normCloud, normRel string) (string, bool, error) {
	if normCloud == "" || len(rules) == 0 {
		return "", false, nil
	}
	var (
		bestRule   config.StrmPrefixRule
		bestPrefix string
		bestSuffix string
		found      bool
	)
	for _, rule := range rules {
		if strings.TrimSpace(rule.LocalSubdir) == "" {
			continue
		}
		normPrefix := normalizeCloudPath(rule.CloudPrefix)
		if normPrefix == "" {
			continue
		}
		suffix, matched := matchCloudPrefix(normCloud, normPrefix)
		if !matched {
			continue
		}
		if !found || len(normPrefix) > len(bestPrefix) {
			bestRule = rule
			bestPrefix = normPrefix
			bestSuffix = suffix
			found = true
		}
	}
	if !found {
		return "", false, nil
	}

	localSubdir, err := sanitizeRelSegments(bestRule.LocalSubdir)
	if err != nil {
		return "", false, err
	}
	cleanSuffix, err := sanitizeOptionalRelSegments(bestSuffix)
	if err != nil {
		return "", false, err
	}

	var tail string
	lowerSuffix := strings.ToLower(cleanSuffix)
	lowerRel := strings.ToLower(normRel)
	switch {
	case cleanSuffix == "":
		tail = normRel
	case normRel == "":
		tail = cleanSuffix
	case strings.HasPrefix(lowerRel, lowerSuffix+"/"):
		tail = normRel
	default:
		// cleanSuffix is derived authoritatively from cloudTargetDir under bestPrefix;
		// prefer it over truncated, ancestor-prefixed, or mismatched relDir values to avoid path doubling.
		tail = cleanSuffix
	}
	if tail == "" {
		return localSubdir, true, nil
	}
	return localSubdir + "/" + tail, true, nil
}

// ResolveLocalDir resolves the full local STRM output directory for a media item.
func ResolveLocalDir(cfg config.AppConfig, categoryID, cloudTargetDir, relDir string) (string, error) {
	outputRoot, err := ResolveOutputRoot(cfg)
	if err != nil {
		return "", err
	}
	rel, err := ResolveCategoryRelDir(cfg, categoryID, cloudTargetDir, relDir)
	if err != nil {
		return "", err
	}
	return SafeJoinUnderRoot(outputRoot, rel)
}

// ResolveExtraDirLocalPath resolves a local directory path for an extra sync directory under outputRoot.
func ResolveExtraDirLocalPath(outputRoot, localSubdir, relSubPath string) (string, error) {
	sub, err := sanitizeOptionalRelSegments(localSubdir)
	if err != nil {
		return "", err
	}
	rel, err := sanitizeOptionalRelSegments(relSubPath)
	if err != nil {
		return "", err
	}
	var combined string
	switch {
	case sub != "" && rel != "":
		combined = sub + "/" + rel
	case sub != "":
		combined = sub
	case rel != "":
		combined = rel
	default:
		return "", errors.New("额外同步目录的本地相对路径不能为空")
	}
	return SafeJoinUnderRoot(outputRoot, combined)
}

// StrmFileNameForVideo returns the corresponding .strm filename with the video's extension replaced.
func StrmFileNameForVideo(videoName string) string {
	trimmed := strings.TrimSpace(videoName)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return ""
	}
	base := path.Base(strings.ReplaceAll(trimmed, `\`, "/"))
	if base == "" || base == "/" || base == "." || base == ".." {
		return ""
	}
	if idx := strings.LastIndex(base, "."); idx > 0 {
		return base[:idx] + ".strm"
	}
	return base + ".strm"
}

func normalizeCloudPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, `\`, "/")
	cleaned := path.Clean(s)
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func joinCloudPath(dir, name string) string {
	cleanName := strings.Trim(strings.ReplaceAll(strings.TrimSpace(name), `\`, "/"), "/")
	normDir := normalizeCloudPath(dir)
	if normDir == "" {
		return cleanName
	}
	if cleanName == "" {
		return normDir
	}
	if normDir == "/" {
		return "/" + cleanName
	}
	return strings.TrimRight(normDir, "/") + "/" + cleanName
}

func matchCloudPrefix(fullPath, prefix string) (suffix string, matched bool) {
	normFull := normalizeCloudPath(fullPath)
	normPrefix := normalizeCloudPath(prefix)
	if normFull == "" || normPrefix == "" {
		return "", false
	}
	// Normalize leading slash mismatch on virtual cloud paths (e.g. "/115open/..." vs "115open/...").
	if filepath.VolumeName(normFull) == "" && filepath.VolumeName(normPrefix) == "" {
		if strings.HasPrefix(normFull, "/") != strings.HasPrefix(normPrefix, "/") {
			if !strings.HasPrefix(normFull, "/") {
				normFull = "/" + normFull
			}
			if !strings.HasPrefix(normPrefix, "/") {
				normPrefix = "/" + normPrefix
			}
		}
	}
	if normPrefix == "/" {
		if strings.HasPrefix(normFull, "/") {
			return strings.TrimPrefix(normFull, "/"), true
		}
		return "", false
	}
	if normFull == normPrefix {
		return "", true
	}
	if strings.HasPrefix(normFull, normPrefix+"/") {
		return strings.TrimPrefix(normFull, normPrefix+"/"), true
	}
	return "", false
}
