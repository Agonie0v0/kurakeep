package archive

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

var singleArchiveExts = map[string]struct{}{
	".zip":  {},
	".rar":  {},
	".7z":   {},
	".tar":  {},
	".gz":   {},
	".tgz":  {},
	".bz2":  {},
	".tbz2": {},
	".xz":   {},
	".txz":  {},
	".iso":  {},
	".cab":  {},
}

var compoundArchiveExts = []string{
	".tar.gz",
	".tar.bz2",
	".tar.xz",
}

var subtitleExts = map[string]struct{}{
	".srt": {},
	".ass": {},
	".ssa": {},
	".vtt": {},
	".sub": {},
	".idx": {},
	".sup": {},
}

var (
	reRarPart    = regexp.MustCompile(`(?i)^(.+)\.part(\d+)\.rar$`)
	reExtNumVol  = regexp.MustCompile(`(?i)^(.+)\.(7z|zip|rar|tar)\.(\d{3,})$`)
	reRarLegacy  = regexp.MustCompile(`(?i)^(.+)\.r(\d{2,3})$`)
	reZipSplit   = regexp.MustCompile(`(?i)^(.+)\.z(\d{2,3})$`)
	reGenericNum = regexp.MustCompile(`(?i)^(.+)\.(\d{3})$`)
)

// IsArchiveName reports whether name looks like a supported single or multi-volume archive (case-insensitive).
func IsArchiveName(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return false
	}
	lower := strings.ToLower(trimmed)
	if reRarPart.MatchString(lower) ||
		reExtNumVol.MatchString(lower) ||
		reRarLegacy.MatchString(lower) ||
		reZipSplit.MatchString(lower) {
		return true
	}
	if m := reGenericNum.FindStringSubmatch(lower); len(m) == 3 {
		if n, err := strconv.Atoi(m[2]); err == nil && n >= 1 && n <= 999 {
			return true
		}
	}
	if idx := strings.LastIndex(lower, "."); idx > 0 {
		_, ok := singleArchiveExts[lower[idx:]]
		return ok
	}
	return false
}

// IsSubtitleName reports whether name has a supported subtitle extension (case-insensitive).
func IsSubtitleName(name string) bool {
	trimmed := strings.TrimSpace(name)
	idx := strings.LastIndex(trimmed, ".")
	if idx <= 0 {
		return false
	}
	_, ok := subtitleExts[strings.ToLower(trimmed[idx:])]
	return ok
}

// stripArchiveBaseName removes known compound archive extensions or the final extension from name.
func stripArchiveBaseName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "extracted"
	}
	lower := strings.ToLower(trimmed)
	for _, ext := range compoundArchiveExts {
		if strings.HasSuffix(lower, ext) && len(trimmed) > len(ext) {
			return cleanBaseName(trimmed[:len(trimmed)-len(ext)])
		}
	}
	if idx := strings.LastIndex(trimmed, "."); idx > 0 {
		return cleanBaseName(trimmed[:idx])
	}
	return cleanBaseName(trimmed)
}

func cleanBaseName(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, `\`, "_")
	s = strings.TrimRight(s, ". ")
	if s == "" || s == "." || s == ".." {
		return "extracted"
	}
	return s
}

// DefaultDestDir safely joins parentRef and baseName to form the default destination cloud directory.
func DefaultDestDir(parentRef, baseName string) string {
	leaf := cleanBaseName(baseName)
	parent := strings.TrimSpace(strings.ReplaceAll(parentRef, `\`, "/"))
	if parent == "" || parent == "/" {
		return "/" + leaf
	}
	if strings.HasPrefix(parent, "/") {
		cleaned := path.Clean(parent)
		if cleaned == "/" || cleaned == "." {
			return "/" + leaf
		}
		return cleaned + "/" + leaf
	}
	return strings.TrimRight(parent, "/") + "/" + leaf
}
