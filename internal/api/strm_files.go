package api

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/strm"
)

const (
	maxStrmSearchResults = 1000
	maxStrmTextFileBytes = 2 << 20 // 2 MiB
)

var (
	strmReadableTextExts = map[string]struct{}{
		".strm": {},
		".nfo":  {},
		".srt":  {},
		".ass":  {},
		".ssa":  {},
		".vtt":  {},
		".txt":  {},
		".json": {},
		".xml":  {},
	}
	strmWritableTextExts = map[string]struct{}{
		".strm": {},
		".nfo":  {},
		".srt":  {},
		".ass":  {},
		".ssa":  {},
		".vtt":  {},
	}
	strmSubtitleExts = map[string]struct{}{
		".srt": {},
		".ass": {},
		".ssa": {},
		".vtt": {},
		".sub": {},
		".idx": {},
		".sup": {},
	}
	strmImageExts = map[string]struct{}{
		".jpg":  {},
		".jpeg": {},
		".png":  {},
		".webp": {},
		".gif":  {},
	}
	strmCompanionSubtitleExts = map[string]struct{}{
		".srt": {},
		".ass": {},
		".ssa": {},
		".vtt": {},
		".sub": {},
		".idx": {},
		".sup": {},
	}
	strmValidFilterTypes = map[string]struct{}{
		"":         {},
		"all":      {},
		"strm":     {},
		"subtitle": {},
		"nfo":      {},
		"image":    {},
		"other":    {},
	}
)

type strmFileEntry struct {
	Name       string `json:"name"`
	RelPath    string `json:"rel_path"`
	IsDir      bool   `json:"is_dir"`
	Kind       string `json:"kind"`
	Size       int64  `json:"size"`
	Mtime      int64  `json:"mtime"`
	ChildCount int    `json:"child_count"`
}

type strmFilesStats struct {
	TotalFiles    int   `json:"total_files"`
	StrmCount     int   `json:"strm_count"`
	SubtitleCount int   `json:"subtitle_count"`
	NfoCount      int   `json:"nfo_count"`
	ImageCount    int   `json:"image_count"`
	DirCount      int   `json:"dir_count"`
	TotalBytes    int64 `json:"total_bytes"`
}

type strmFilesListResponse struct {
	Enabled     bool            `json:"enabled"`
	OutputRoot  string          `json:"output_root"`
	Exists      bool            `json:"exists"`
	Writable    bool            `json:"writable"`
	CurrentPath string          `json:"current_path"`
	ParentPath  string          `json:"parent_path"`
	SearchMode  bool            `json:"search_mode"`
	Truncated   bool            `json:"truncated"`
	Stats       strmFilesStats  `json:"stats"`
	Items       []strmFileEntry `json:"items"`
}

type strmFileContentResponse struct {
	RelPath    string `json:"rel_path"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Size       int64  `json:"size"`
	Mtime      int64  `json:"mtime"`
	Content    string `json:"content"`
	Target     string `json:"target,omitempty"`
	TargetKind string `json:"target_kind,omitempty"`
	Backend    string `json:"backend,omitempty"`
	Ref        string `json:"ref,omitempty"`
}

type strmFileWriteResponse struct {
	OK         bool   `json:"ok"`
	RelPath    string `json:"rel_path"`
	Size       int64  `json:"size"`
	Mtime      int64  `json:"mtime"`
	Target     string `json:"target,omitempty"`
	TargetKind string `json:"target_kind,omitempty"`
}

type strmFileRenameResponse struct {
	OK                bool     `json:"ok"`
	OldPath           string   `json:"old_path"`
	NewPath           string   `json:"new_path"`
	RenamedCompanions []string `json:"renamed_companions"`
}

type strmFilesDeleteResponse struct {
	OK               bool     `json:"ok"`
	DeletedCount     int      `json:"deleted_count"`
	DeletedPaths     []string `json:"deleted_paths"`
	CompanionDeleted int      `json:"companion_deleted"`
	PrunedDirs       []string `json:"pruned_dirs"`
	Warnings         []string `json:"warnings"`
}

type strmPruneEmptyDirsResponse struct {
	OK          bool     `json:"ok"`
	PrunedCount int      `json:"pruned_count"`
	PrunedDirs  []string `json:"pruned_dirs"`
}

type strmSandbox struct {
	absRoot    string
	realRoot   string
	outputRoot string
	exists     bool
	writable   bool
}

func (s *Server) resolveStrmSandbox(cfg config.AppConfig) (strmSandbox, error) {
	raw := strings.TrimSpace(cfg.EffectiveStrmOutputRoot())
	if raw == "" {
		return strmSandbox{outputRoot: ""}, errors.New("未配置 STRM 输出根目录")
	}

	resolved, err := strm.ResolveOutputRoot(cfg)
	if err != nil {
		return strmSandbox{outputRoot: raw}, err
	}
	if err := validateLocalPathBoundary(resolved, "STRM 输出根目录", s.dbDataDir()); err != nil {
		return strmSandbox{outputRoot: resolved}, err
	}

	info, statErr := os.Stat(resolved)
	if statErr != nil || !info.IsDir() {
		if statErr != nil && !os.IsNotExist(statErr) {
			return strmSandbox{outputRoot: resolved}, fmt.Errorf("访问 STRM 输出目录失败: %w", statErr)
		}
		return strmSandbox{outputRoot: resolved}, errors.New("STRM 输出目录不存在")
	}

	realRoot := evalSymlinksBestEffort(resolved)
	writable, _ := probeDirectoryWritable(resolved)
	return strmSandbox{
		absRoot:    resolved,
		realRoot:   realRoot,
		outputRoot: resolved,
		exists:     true,
		writable:   writable,
	}, nil
}

// sanitizeStrmRelPath validates and normalizes a POSIX relative path for STRM sandbox APIs.
// When allowRoot is true, "" and "/" represent the sandbox root and return "".
func sanitizeStrmRelPath(raw string, allowRoot bool) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", errors.New("路径包含非法空字符")
	}

	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || (allowRoot && trimmed == "/") {
		if allowRoot {
			return "", nil
		}
		return "", errors.New("路径不能为空或指向根目录")
	}

	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) {
		return "", errors.New("禁止使用绝对路径")
	}
	if filepath.IsAbs(trimmed) || filepath.VolumeName(trimmed) != "" || isWindowsDriveRootSyntax(trimmed) {
		return "", errors.New("禁止使用绝对或跨盘符路径")
	}

	slash := strings.ReplaceAll(trimmed, `\`, "/")
	parts := strings.Split(slash, "/")
	segs := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		if seg == "." {
			continue
		}
		if seg == ".." {
			return "", errors.New("禁止路径穿越 (..)")
		}
		if strings.Contains(seg, ":") {
			return "", errors.New("路径包含非法字符 (:)")
		}
		for _, r := range seg {
			if r < 0x20 || r == 0x7f {
				return "", errors.New("路径包含非法控制字符")
			}
		}
		segs = append(segs, seg)
	}

	if len(segs) == 0 {
		if allowRoot {
			return "", nil
		}
		return "", errors.New("禁止操作 STRM 根目录本身")
	}
	return path.Join(segs...), nil
}

func isStrictlyWithinOSDir(parent, child string) bool {
	if !isWithinOSDir(parent, child) {
		return false
	}
	return normalizeOSPathForCompare(parent) != normalizeOSPathForCompare(child)
}

// resolveSymlinkOrReparse resolves a symlink or Windows reparse point (such as an NTFS junction)
// to its canonical target path. On Go 1.23+ for Windows, NTFS junctions carry ModeIrregular and
// are not followed by filepath.EvalSymlinks, whereas os.Readlink returns their target.
func resolveSymlinkOrReparse(p string) (string, error) {
	cur := filepath.Clean(p)
	for depth := 0; depth < 16; depth++ {
		resolved, evalErr := filepath.EvalSymlinks(cur)
		if evalErr != nil {
			linkDest, rlErr := os.Readlink(cur)
			if rlErr != nil || linkDest == "" {
				return "", evalErr
			}
			cand := linkDest
			if !filepath.IsAbs(cand) {
				cand = filepath.Join(filepath.Dir(cur), cand)
			}
			return evalSymlinksBestEffort(filepath.Clean(cand)), evalErr
		}
		resolved = filepath.Clean(resolved)
		if normalizeOSPathForCompare(resolved) != normalizeOSPathForCompare(cur) {
			return resolved, nil
		}
		linkDest, rlErr := os.Readlink(cur)
		if rlErr != nil || linkDest == "" {
			return resolved, nil
		}
		cand := linkDest
		if !filepath.IsAbs(cand) {
			cand = filepath.Join(filepath.Dir(cur), cand)
		}
		cand = filepath.Clean(cand)
		if normalizeOSPathForCompare(cand) == normalizeOSPathForCompare(cur) {
			return resolved, nil
		}
		cur = cand
	}
	return "", errors.New("符号链接层级过深")
}

// checkStrmSymlinkWithinRoot walks every path component from absRoot down to absTarget,
// rejecting any symlink or reparse point that resolves outside realRoot (or back to root when !allowRoot).
func checkStrmSymlinkWithinRoot(absRoot, realRoot, absTarget string, allowRoot bool) (string, error) {
	if !isWithinOSDir(absRoot, absTarget) {
		return "", errors.New("路径超出 STRM 输出目录边界")
	}
	if !allowRoot && !isStrictlyWithinOSDir(absRoot, absTarget) {
		return "", errors.New("禁止操作 STRM 根目录本身")
	}

	relOS, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return "", errors.New("路径超出 STRM 输出目录边界")
	}
	relOS = filepath.Clean(relOS)
	if relOS == "." {
		if !allowRoot {
			return "", errors.New("禁止操作 STRM 根目录本身")
		}
		return realRoot, nil
	}

	cur := absRoot
	for _, seg := range strings.Split(filepath.ToSlash(relOS), "/") {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		fi, lErr := os.Lstat(cur)
		if lErr != nil {
			if errors.Is(lErr, os.ErrNotExist) {
				break
			}
			return "", fmt.Errorf("检查路径失败: %w", lErr)
		}
		if isSymlinkOrReparse(fi.Mode()) {
			resolved, evalErr := resolveSymlinkOrReparse(cur)
			if evalErr != nil {
				if resolved == "" || !isWithinOSDir(realRoot, resolved) {
					return "", errors.New("拒绝访问符号链接越界路径")
				}
				return "", errors.New("符号链接目标不存在或无法访问")
			}
			if !isWithinOSDir(realRoot, resolved) {
				return "", errors.New("拒绝访问符号链接越界路径")
			}
			if !allowRoot && cur == absTarget && !isStrictlyWithinOSDir(realRoot, resolved) {
				return "", errors.New("禁止通过符号链接操作 STRM 根目录本身")
			}
		}
	}

	realTarget := evalSymlinksBestEffort(absTarget)
	if !isWithinOSDir(realRoot, realTarget) {
		return "", errors.New("拒绝访问符号链接越界路径")
	}
	if !allowRoot && !isStrictlyWithinOSDir(realRoot, realTarget) {
		return "", errors.New("禁止操作 STRM 根目录本身")
	}
	return realTarget, nil
}

func (sb strmSandbox) resolveRelPath(raw string, allowRoot bool) (cleanRel string, absTarget string, realTarget string, err error) {
	cleanRel, err = sanitizeStrmRelPath(raw, allowRoot)
	if err != nil {
		return "", "", "", err
	}
	if cleanRel == "" {
		return "", sb.absRoot, sb.realRoot, nil
	}

	absTarget = filepath.Clean(filepath.Join(sb.absRoot, filepath.FromSlash(cleanRel)))
	realTarget, err = checkStrmSymlinkWithinRoot(sb.absRoot, sb.realRoot, absTarget, allowRoot)
	if err != nil {
		return "", "", "", err
	}
	return cleanRel, absTarget, realTarget, nil
}

func classifyStrmFileKind(name string, isDir bool) string {
	if isDir {
		return "dir"
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext == ".strm" {
		return "strm"
	}
	if _, ok := strmSubtitleExts[ext]; ok {
		return "subtitle"
	}
	if ext == ".nfo" {
		return "nfo"
	}
	if _, ok := strmImageExts[ext]; ok {
		return "image"
	}
	return "other"
}

func isStrmReadableTextExt(name string) bool {
	_, ok := strmReadableTextExts[strings.ToLower(filepath.Ext(name))]
	return ok
}

func isStrmWritableTextExt(name string) bool {
	_, ok := strmWritableTextExts[strings.ToLower(filepath.Ext(name))]
	return ok
}

func validateStrmNewFileName(name string) error {
	if strings.ContainsRune(name, 0) {
		return errors.New("新名称包含非法空字符")
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return errors.New("新名称不能为空")
	}
	if trimmed == "." || trimmed == ".." || strings.Contains(trimmed, "..") {
		return errors.New("新名称不能为 . 或包含 ..")
	}
	if strings.ContainsAny(trimmed, `/\`) {
		return errors.New("新名称不能包含路径分隔符")
	}
	if strings.ContainsAny(trimmed, `<>:"|?*`) {
		return errors.New(`新名称不能包含非法字符 (< > : " | ? *)`)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return errors.New("新名称不能包含控制字符")
		}
	}
	if filepath.Base(trimmed) != trimmed {
		return errors.New("新名称无效")
	}
	return nil
}

// compareNaturalFold compares two strings naturally (numeric runs by value) and case-insensitively.
func compareNaturalFold(a, b string) int {
	la := strings.ToLower(a)
	lb := strings.ToLower(b)
	ia, ib := 0, 0
	for ia < len(la) && ib < len(lb) {
		ca, cb := la[ia], lb[ib]
		if ca >= '0' && ca <= '9' && cb >= '0' && cb <= '9' {
			ja := ia
			for ja < len(la) && la[ja] >= '0' && la[ja] <= '9' {
				ja++
			}
			jb := ib
			for jb < len(lb) && lb[jb] >= '0' && lb[jb] <= '9' {
				jb++
			}
			na := strings.TrimLeft(la[ia:ja], "0")
			nb := strings.TrimLeft(lb[ib:jb], "0")
			if len(na) != len(nb) {
				if len(na) < len(nb) {
					return -1
				}
				return 1
			}
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			// Equal numeric value; prefer shorter leading-zero sequence.
			if (ja - ia) != (jb - ib) {
				if (ja - ia) < (jb - ib) {
					return -1
				}
				return 1
			}
			ia, ib = ja, jb
			continue
		}
		if ca != cb {
			if ca < cb {
				return -1
			}
			return 1
		}
		ia++
		ib++
	}
	if ia < len(la) {
		return 1
	}
	if ib < len(lb) {
		return -1
	}
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func accumulateStrmStats(stats *strmFilesStats, entry strmFileEntry) {
	if entry.IsDir {
		stats.DirCount++
		return
	}
	stats.TotalFiles++
	stats.TotalBytes += entry.Size
	switch entry.Kind {
	case "strm":
		stats.StrmCount++
	case "subtitle":
		stats.SubtitleCount++
	case "nfo":
		stats.NfoCount++
	case "image":
		stats.ImageCount++
	}
}

func isSymlinkOrReparse(mode fs.FileMode) bool {
	return mode&fs.ModeSymlink != 0 || mode&fs.ModeIrregular != 0
}

func countDirectValidChildren(absDir, realRoot string) int {
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return 0
	}
	count := 0
	for _, de := range entries {
		if isSymlinkOrReparse(de.Type()) {
			childAbs := filepath.Join(absDir, de.Name())
			resolved, evalErr := resolveSymlinkOrReparse(childAbs)
			if evalErr != nil || !isWithinOSDir(realRoot, resolved) {
				continue
			}
		}
		count++
	}
	return count
}

func parseStrmTargetInfo(content string) (target, targetKind, backend, ref string) {
	cleaned := strings.TrimPrefix(content, "\uFEFF")
	for _, line := range strings.Split(cleaned, "\n") {
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if trimmed != "" {
			target = trimmed
			break
		}
	}
	if target == "" {
		return "", "", "", ""
	}

	lower := strings.ToLower(target)
	switch {
	case strings.Contains(target, "/strm/play/"):
		targetKind = "kurakeep_302"
		backend, ref = extractKuraKeep302BackendRef(target)
	case strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://"):
		targetKind = "http_url"
	default:
		targetKind = "local_path"
	}
	return target, targetKind, backend, ref
}

func extractKuraKeep302BackendRef(target string) (backend, ref string) {
	rawPath := ""
	if u, err := url.Parse(target); err == nil && u != nil {
		rawPath = u.EscapedPath()
		if rawPath == "" {
			rawPath = u.Path
		}
	}
	if rawPath == "" {
		rawPath = target
		if qIdx := strings.IndexAny(rawPath, "?#"); qIdx >= 0 {
			rawPath = rawPath[:qIdx]
		}
	}

	const marker = "/strm/play/"
	idx := strings.Index(rawPath, marker)
	if idx < 0 {
		return "", ""
	}
	rest := rawPath[idx+len(marker):]
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		return "", ""
	}

	bRaw, err := url.PathUnescape(parts[0])
	if err != nil {
		bRaw = parts[0]
	}
	rRaw, err := url.PathUnescape(parts[1])
	if err != nil {
		rRaw = parts[1]
	}

	backend = strings.ToLower(strings.TrimSpace(bRaw))
	ref = strings.TrimSpace(rRaw)

	// For cd2/local playback refs encoded via base64.RawURLEncoding, decode to cloud_path
	// so the frontend can pass it directly to /api/strm/test-play.
	if (backend == config.BackendCD2 || backend == config.BackendLocal) && ref != "" {
		if decoded, decErr := strm.DecodePlaybackRefCD2(ref); decErr == nil && isPrintableUTF8Path(decoded) {
			ref = decoded
		}
	}
	return backend, ref
}

func isPrintableUTF8Path(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func atomicWriteStrmTextFile(absTarget string, data []byte, perm fs.FileMode) error {
	parentDir := filepath.Dir(absTarget)
	tmp, err := os.CreateTemp(parentDir, ".kurakeep-strm-edit-*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭临时文件失败: %w", err)
	}
	if perm == 0 {
		perm = 0o644
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		return fmt.Errorf("设置文件权限失败: %w", err)
	}
	if err := os.Rename(tmpPath, absTarget); err != nil {
		return fmt.Errorf("原子替换目标文件失败: %w", err)
	}
	cleanup = false
	return nil
}

type strmCompanionMatch struct {
	name   string
	suffix string // portion after oldStem, preserving original casing
	abs    string
	rel    string
}

func findStrmCompanions(absRoot, realRoot, absDir, strmFileName string) []strmCompanionMatch {
	ext := filepath.Ext(strmFileName)
	if !strings.EqualFold(ext, ".strm") {
		return nil
	}
	oldStem := strings.TrimSuffix(strmFileName, ext)
	if oldStem == "" {
		return nil
	}

	entries, err := os.ReadDir(absDir)
	if err != nil {
		return nil
	}

	relDirOS, rErr := filepath.Rel(absRoot, absDir)
	if rErr != nil {
		return nil
	}
	relDir := filepath.ToSlash(filepath.Clean(relDirOS))
	if relDir == "." {
		relDir = ""
	}

	matches := make([]strmCompanionMatch, 0)
	for _, de := range entries {
		name := de.Name()
		if name == strmFileName || de.IsDir() || isSymlinkOrReparse(de.Type()) {
			continue
		}
		if len(name) <= len(oldStem) || !strings.EqualFold(name[:len(oldStem)], oldStem) {
			continue
		}

		suffix := name[len(oldStem):]
		suffixLower := strings.ToLower(suffix)
		matched := false

		switch {
		case suffixLower == ".nfo":
			matched = true
		case strings.HasPrefix(suffixLower, "-poster.") && len(suffixLower) > len("-poster."):
			matched = true
		case strings.HasPrefix(suffixLower, "-fanart.") && len(suffixLower) > len("-fanart."):
			matched = true
		case strings.HasPrefix(suffixLower, "-thumb.") && len(suffixLower) > len("-thumb."):
			matched = true
		default:
			cExt := strings.ToLower(filepath.Ext(name))
			if _, ok := strmCompanionSubtitleExts[cExt]; ok {
				first := suffix[0]
				if first == '.' || first == '-' || first == '_' || first == ' ' {
					matched = true
				}
			}
		}

		if !matched {
			continue
		}

		childAbs := filepath.Clean(filepath.Join(absDir, name))
		if _, symErr := checkStrmSymlinkWithinRoot(absRoot, realRoot, childAbs, false); symErr != nil {
			continue
		}

		childRel := name
		if relDir != "" {
			childRel = path.Join(relDir, name)
		}
		matches = append(matches, strmCompanionMatch{
			name:   name,
			suffix: suffix,
			abs:    childAbs,
			rel:    childRel,
		})
	}

	sort.Slice(matches, func(i, j int) bool {
		return compareNaturalFold(matches[i].name, matches[j].name) < 0
	})
	return matches
}

func (s *Server) handleListStrmFiles(w http.ResponseWriter, r *http.Request) {
	rawPath := r.URL.Query().Get("path")
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	typeFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))

	if _, ok := strmValidFilterTypes[typeFilter]; !ok {
		writeError(w, http.StatusBadRequest, "不支持的文件类型过滤参数")
		return
	}

	// Validate path syntax up-front so path traversal / NUL / absolute paths always get 400.
	if _, err := sanitizeStrmRelPath(rawPath, true); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	sb, sbErr := s.resolveStrmSandbox(cfg)
	if sbErr != nil || !sb.exists {
		writeJSON(w, http.StatusOK, strmFilesListResponse{
			Enabled:     cfg.Strm.Enabled,
			OutputRoot:  sb.outputRoot,
			Exists:      false,
			Writable:    false,
			CurrentPath: "",
			ParentPath:  "",
			SearchMode:  false,
			Truncated:   false,
			Stats:       strmFilesStats{},
			Items:       make([]strmFileEntry, 0),
		})
		return
	}

	cleanRel, absTarget, _, err := sb.resolveRelPath(rawPath, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	targetInfo, statErr := os.Stat(absTarget)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "目标目录不存在")
			return
		}
		writeError(w, http.StatusBadRequest, fmt.Sprintf("无法访问目录: %v", statErr))
		return
	}
	if !targetInfo.IsDir() {
		writeError(w, http.StatusBadRequest, "目标路径不是目录")
		return
	}

	parentPath := ""
	if cleanRel != "" {
		p := path.Dir(cleanRel)
		if p != "." && p != "/" {
			parentPath = p
		}
	}

	searchMode := q != "" || (typeFilter != "" && typeFilter != "all")
	stats := strmFilesStats{}
	items := make([]strmFileEntry, 0)
	truncated := false

	if !searchMode {
		entries, readErr := os.ReadDir(absTarget)
		if readErr != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("读取目录失败: %v", readErr))
			return
		}

		for _, de := range entries {
			name := de.Name()
			childAbs := filepath.Join(absTarget, name)
			var (
				isDir bool
				info  fs.FileInfo
				iErr  error
			)
			if isSymlinkOrReparse(de.Type()) {
				resolved, evalErr := resolveSymlinkOrReparse(childAbs)
				if evalErr != nil || !isWithinOSDir(sb.realRoot, resolved) {
					continue
				}
				info, iErr = os.Stat(childAbs)
				if iErr != nil {
					continue
				}
				isDir = info.IsDir()
			} else {
				isDir = de.IsDir()
				info, iErr = de.Info()
				if iErr != nil {
					continue
				}
			}

			childRel := name
			if cleanRel != "" {
				childRel = path.Join(cleanRel, name)
			}

			kind := classifyStrmFileKind(name, isDir)
			size := int64(0)
			childCount := 0
			if isDir {
				childCount = countDirectValidChildren(childAbs, sb.realRoot)
			} else {
				size = info.Size()
			}

			entry := strmFileEntry{
				Name:       name,
				RelPath:    childRel,
				IsDir:      isDir,
				Kind:       kind,
				Size:       size,
				Mtime:      info.ModTime().Unix(),
				ChildCount: childCount,
			}
			accumulateStrmStats(&stats, entry)
			items = append(items, entry)
		}

		sort.Slice(items, func(i, j int) bool {
			if items[i].IsDir != items[j].IsDir {
				return items[i].IsDir
			}
			return compareNaturalFold(items[i].Name, items[j].Name) < 0
		})
	} else {
		qLower := strings.ToLower(q)
		errLimitReached := errors.New("search limit reached")

		_ = filepath.WalkDir(absTarget, func(p string, d fs.DirEntry, wErr error) error {
			if wErr != nil || d == nil {
				return nil
			}
			if normalizeOSPathForCompare(p) == normalizeOSPathForCompare(absTarget) {
				return nil
			}

			if isSymlinkOrReparse(d.Type()) {
				if d.IsDir() {
					return fs.SkipDir
				}
				resolved, evalErr := resolveSymlinkOrReparse(p)
				if evalErr != nil || !isWithinOSDir(sb.realRoot, resolved) {
					return nil
				}
				st, stErr := os.Stat(p)
				if stErr != nil || st.IsDir() {
					return nil
				}
			}
			if d.IsDir() {
				return nil
			}

			relOS, relErr := filepath.Rel(sb.absRoot, p)
			if relErr != nil {
				return nil
			}
			relPosix := filepath.ToSlash(filepath.Clean(relOS))
			name := d.Name()
			kind := classifyStrmFileKind(name, false)

			if typeFilter != "" && typeFilter != "all" && kind != typeFilter {
				return nil
			}
			if qLower != "" &&
				!strings.Contains(strings.ToLower(name), qLower) &&
				!strings.Contains(strings.ToLower(relPosix), qLower) {
				return nil
			}

			if len(items) >= maxStrmSearchResults {
				truncated = true
				return errLimitReached
			}

			info, iErr := d.Info()
			if iErr != nil {
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				if st, stErr := os.Stat(p); stErr == nil {
					info = st
				}
			}

			entry := strmFileEntry{
				Name:       name,
				RelPath:    relPosix,
				IsDir:      false,
				Kind:       kind,
				Size:       info.Size(),
				Mtime:      info.ModTime().Unix(),
				ChildCount: 0,
			}
			accumulateStrmStats(&stats, entry)
			items = append(items, entry)
			return nil
		})

		sort.Slice(items, func(i, j int) bool {
			return compareNaturalFold(items[i].RelPath, items[j].RelPath) < 0
		})
	}

	writeJSON(w, http.StatusOK, strmFilesListResponse{
		Enabled:     cfg.Strm.Enabled,
		OutputRoot:  sb.outputRoot,
		Exists:      true,
		Writable:    sb.writable,
		CurrentPath: cleanRel,
		ParentPath:  parentPath,
		SearchMode:  searchMode,
		Truncated:   truncated,
		Stats:       stats,
		Items:       items,
	})
}

func (s *Server) handleReadStrmFileContent(w http.ResponseWriter, r *http.Request) {
	rawPath := r.URL.Query().Get("path")

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	sb, sbErr := s.resolveStrmSandbox(cfg)
	if sbErr != nil || !sb.exists {
		msg := "STRM 输出目录未配置或不存在"
		if sbErr != nil {
			msg = sbErr.Error()
		}
		writeError(w, http.StatusBadRequest, msg)
		return
	}

	cleanRel, absTarget, _, err := sb.resolveRelPath(rawPath, false)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	info, statErr := os.Stat(absTarget)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "文件不存在")
			return
		}
		writeError(w, http.StatusBadRequest, fmt.Sprintf("读取文件状态失败: %v", statErr))
		return
	}
	if info.IsDir() {
		writeError(w, http.StatusBadRequest, "不能读取目录内容")
		return
	}
	if !info.Mode().IsRegular() {
		writeError(w, http.StatusBadRequest, "仅支持读取常规文件")
		return
	}

	name := filepath.Base(absTarget)
	if !isStrmReadableTextExt(name) {
		writeError(w, http.StatusBadRequest, "不支持预览该类型文件")
		return
	}
	if info.Size() > maxStrmTextFileBytes {
		writeError(w, http.StatusBadRequest, "文件超过 2MB 大小上限")
		return
	}

	raw, readErr := os.ReadFile(absTarget)
	if readErr != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("读取文件内容失败: %v", readErr))
		return
	}
	if len(raw) > maxStrmTextFileBytes {
		writeError(w, http.StatusBadRequest, "文件超过 2MB 大小上限")
		return
	}

	content := string(raw)
	kind := classifyStrmFileKind(name, false)

	resp := strmFileContentResponse{
		RelPath: cleanRel,
		Name:    name,
		Kind:    kind,
		Size:    int64(len(raw)),
		Mtime:   info.ModTime().Unix(),
		Content: content,
	}
	if kind == "strm" {
		target, targetKind, backend, ref := parseStrmTargetInfo(content)
		resp.Target = target
		resp.TargetKind = targetKind
		resp.Backend = backend
		resp.Ref = ref
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleWriteStrmFileContent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	sb, sbErr := s.resolveStrmSandbox(cfg)
	if sbErr != nil || !sb.exists {
		msg := "STRM 输出目录未配置或不存在"
		if sbErr != nil {
			msg = sbErr.Error()
		}
		writeError(w, http.StatusBadRequest, msg)
		return
	}

	cleanRel, absTarget, _, err := sb.resolveRelPath(req.Path, false)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	linfo, lErr := os.Lstat(absTarget)
	if lErr != nil {
		if errors.Is(lErr, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "目标文件不存在")
			return
		}
		writeError(w, http.StatusBadRequest, fmt.Sprintf("检查目标文件失败: %v", lErr))
		return
	}
	if linfo.IsDir() {
		writeError(w, http.StatusBadRequest, "不能写入目录")
		return
	}
	if isSymlinkOrReparse(linfo.Mode()) {
		writeError(w, http.StatusBadRequest, "拒绝覆盖符号链接文件")
		return
	}
	if !linfo.Mode().IsRegular() {
		writeError(w, http.StatusBadRequest, "仅支持修改常规文件")
		return
	}

	name := filepath.Base(absTarget)
	if !isStrmWritableTextExt(name) {
		writeError(w, http.StatusBadRequest, "仅允许修改 .strm / .nfo / 字幕文本文件")
		return
	}
	if len(req.Content) > maxStrmTextFileBytes {
		writeError(w, http.StatusBadRequest, "文件内容超过 2MB 大小上限")
		return
	}

	kind := classifyStrmFileKind(name, false)
	if kind == "strm" && strings.TrimSpace(req.Content) == "" {
		writeError(w, http.StatusBadRequest, "STRM 文件内容不能为空")
		return
	}

	if err := atomicWriteStrmTextFile(absTarget, []byte(req.Content), linfo.Mode().Perm()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	afterInfo, afterErr := os.Stat(absTarget)
	size := int64(len(req.Content))
	mtime := int64(0)
	if afterErr == nil {
		size = afterInfo.Size()
		mtime = afterInfo.ModTime().Unix()
	}

	resp := strmFileWriteResponse{
		OK:      true,
		RelPath: cleanRel,
		Size:    size,
		Mtime:   mtime,
	}
	if kind == "strm" {
		target, targetKind, _, _ := parseStrmTargetInfo(req.Content)
		resp.Target = target
		resp.TargetKind = targetKind
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRenameStrmFile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path             string `json:"path"`
		NewName          string `json:"new_name"`
		RenameCompanions bool   `json:"rename_companions"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	if err := validateStrmNewFileName(req.NewName); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	newName := strings.TrimSpace(req.NewName)

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	sb, sbErr := s.resolveStrmSandbox(cfg)
	if sbErr != nil || !sb.exists {
		msg := "STRM 输出目录未配置或不存在"
		if sbErr != nil {
			msg = sbErr.Error()
		}
		writeError(w, http.StatusBadRequest, msg)
		return
	}

	cleanRel, absSrc, _, err := sb.resolveRelPath(req.Path, false)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	srcInfo, lErr := os.Lstat(absSrc)
	if lErr != nil {
		if errors.Is(lErr, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "源文件或目录不存在")
			return
		}
		writeError(w, http.StatusBadRequest, fmt.Sprintf("检查源路径失败: %v", lErr))
		return
	}

	oldName := filepath.Base(absSrc)
	if newName == oldName {
		writeError(w, http.StatusBadRequest, "新名称与原名称相同")
		return
	}

	parentDir := filepath.Dir(absSrc)
	absDst := filepath.Clean(filepath.Join(parentDir, newName))
	if _, symErr := checkStrmSymlinkWithinRoot(sb.absRoot, sb.realRoot, absDst, false); symErr != nil {
		writeError(w, http.StatusBadRequest, symErr.Error())
		return
	}

	// Reject collisions with existing items in the same directory (allowing case-only rename of the same item).
	if _, dstErr := os.Lstat(absDst); dstErr == nil {
		if !strings.EqualFold(oldName, newName) {
			writeError(w, http.StatusConflict, "同目录下已存在同名文件或目录")
			return
		}
	} else if !errors.Is(dstErr, os.ErrNotExist) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("检查目标路径失败: %v", dstErr))
		return
	}

	var companions []strmCompanionMatch
	isStrmFile := !srcInfo.IsDir() && srcInfo.Mode()&os.ModeSymlink == 0 && strings.EqualFold(filepath.Ext(oldName), ".strm")
	if isStrmFile && req.RenameCompanions {
		companions = findStrmCompanions(sb.absRoot, sb.realRoot, parentDir, oldName)
	}

	if err := os.Rename(absSrc, absDst); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("重命名失败: %v", err))
		return
	}

	relDir := path.Dir(cleanRel)
	newRel := newName
	if relDir != "." && relDir != "" {
		newRel = path.Join(relDir, newName)
	}

	renamedCompanions := make([]string, 0, len(companions))
	if len(companions) > 0 {
		newStem := strings.TrimSuffix(newName, filepath.Ext(newName))
		if newStem == "" {
			newStem = newName
		}
		for _, comp := range companions {
			compNewName := newStem + comp.suffix
			if validateStrmNewFileName(compNewName) != nil || compNewName == comp.name {
				continue
			}
			compDst := filepath.Clean(filepath.Join(parentDir, compNewName))
			if _, symErr := checkStrmSymlinkWithinRoot(sb.absRoot, sb.realRoot, compDst, false); symErr != nil {
				continue
			}
			if _, existsErr := os.Lstat(compDst); existsErr == nil && !strings.EqualFold(comp.name, compNewName) {
				continue
			}
			if rnErr := os.Rename(comp.abs, compDst); rnErr != nil {
				continue
			}
			compNewRel := compNewName
			if relDir != "." && relDir != "" {
				compNewRel = path.Join(relDir, compNewName)
			}
			renamedCompanions = append(renamedCompanions, compNewRel)
		}
	}

	writeJSON(w, http.StatusOK, strmFileRenameResponse{
		OK:                true,
		OldPath:           cleanRel,
		NewPath:           newRel,
		RenamedCompanions: renamedCompanions,
	})
}

func (s *Server) handleDeleteStrmFiles(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths            []string `json:"paths"`
		DeleteCompanions bool     `json:"delete_companions"`
		PruneEmptyDirs   bool     `json:"prune_empty_dirs"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if len(req.Paths) == 0 {
		writeError(w, http.StatusBadRequest, "请提供要删除的路径列表")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	sb, sbErr := s.resolveStrmSandbox(cfg)
	if sbErr != nil || !sb.exists {
		msg := "STRM 输出目录未配置或不存在"
		if sbErr != nil {
			msg = sbErr.Error()
		}
		writeError(w, http.StatusBadRequest, msg)
		return
	}

	type deleteTarget struct {
		rel string
		abs string
	}
	seen := make(map[string]struct{}, len(req.Paths))
	targets := make([]deleteTarget, 0, len(req.Paths))

	// Validate every path strictly before deleting anything.
	for _, rawPath := range req.Paths {
		cleanRel, absTarget, _, pErr := sb.resolveRelPath(rawPath, false)
		if pErr != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("非法删除路径 %q: %v", rawPath, pErr))
			return
		}
		if _, dup := seen[cleanRel]; dup {
			continue
		}
		seen[cleanRel] = struct{}{}
		targets = append(targets, deleteTarget{rel: cleanRel, abs: absTarget})
	}

	deletedSet := make(map[string]struct{}, len(targets))
	deletedPaths := make([]string, 0, len(targets))
	warnings := make([]string, 0)
	companionDeleted := 0
	candidateParents := make([]string, 0, len(targets))
	parentSeen := make(map[string]struct{}, len(targets))

	recordParent := func(absPath string) {
		p := filepath.Clean(filepath.Dir(absPath))
		if !isStrictlyWithinOSDir(sb.absRoot, p) {
			return
		}
		key := normalizeOSPathForCompare(p)
		if _, ok := parentSeen[key]; !ok {
			parentSeen[key] = struct{}{}
			candidateParents = append(candidateParents, p)
		}
	}

	for _, t := range targets {
		if _, already := deletedSet[t.rel]; already {
			continue
		}
		recordParent(t.abs)

		fi, lErr := os.Lstat(t.abs)
		if lErr != nil {
			if errors.Is(lErr, os.ErrNotExist) {
				warnings = append(warnings, "路径不存在，已跳过: "+t.rel)
				continue
			}
			warnings = append(warnings, fmt.Sprintf("检查路径 %s 失败: %v", t.rel, lErr))
			continue
		}

		isStrmFile := !fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 && strings.EqualFold(filepath.Ext(fi.Name()), ".strm")
		var companions []strmCompanionMatch
		if isStrmFile && req.DeleteCompanions {
			companions = findStrmCompanions(sb.absRoot, sb.realRoot, filepath.Dir(t.abs), fi.Name())
		}

		var rmErr error
		if fi.IsDir() {
			// Defense in depth: never delete OutputRoot itself.
			if !isStrictlyWithinOSDir(sb.absRoot, t.abs) {
				writeError(w, http.StatusBadRequest, "禁止删除 STRM 根目录本身")
				return
			}
			rmErr = os.RemoveAll(t.abs)
		} else {
			rmErr = os.Remove(t.abs)
		}
		if rmErr != nil {
			warnings = append(warnings, fmt.Sprintf("删除 %s 失败: %v", t.rel, rmErr))
			continue
		}

		deletedSet[t.rel] = struct{}{}
		deletedPaths = append(deletedPaths, t.rel)

		for _, comp := range companions {
			if _, already := deletedSet[comp.rel]; already {
				continue
			}
			if cErr := os.Remove(comp.abs); cErr != nil {
				if !errors.Is(cErr, os.ErrNotExist) {
					warnings = append(warnings, fmt.Sprintf("删除伴生文件 %s 失败: %v", comp.rel, cErr))
				}
				continue
			}
			deletedSet[comp.rel] = struct{}{}
			deletedPaths = append(deletedPaths, comp.rel)
			companionDeleted++
		}
	}

	prunedDirs := make([]string, 0)
	if req.PruneEmptyDirs {
		// Prune deepest directories first so ancestors can become empty and be pruned too.
		sort.Slice(candidateParents, func(i, j int) bool {
			return len(candidateParents[i]) > len(candidateParents[j])
		})
		prunedSet := make(map[string]struct{})
		for _, startDir := range candidateParents {
			cur := filepath.Clean(startDir)
			for isStrictlyWithinOSDir(sb.absRoot, cur) {
				entries, readErr := os.ReadDir(cur)
				if readErr != nil || len(entries) > 0 {
					break
				}
				if rmErr := os.Remove(cur); rmErr != nil {
					break
				}
				if relOS, rErr := filepath.Rel(sb.absRoot, cur); rErr == nil {
					relPosix := filepath.ToSlash(filepath.Clean(relOS))
					if _, dup := prunedSet[relPosix]; !dup {
						prunedSet[relPosix] = struct{}{}
						prunedDirs = append(prunedDirs, relPosix)
					}
				}
				parent := filepath.Clean(filepath.Dir(cur))
				if parent == cur {
					break
				}
				cur = parent
			}
		}
	}

	writeJSON(w, http.StatusOK, strmFilesDeleteResponse{
		OK:               true,
		DeletedCount:     len(deletedPaths),
		DeletedPaths:     deletedPaths,
		CompanionDeleted: companionDeleted,
		PrunedDirs:       prunedDirs,
		Warnings:         warnings,
	})
}

func pruneEmptyStrmDirsBottomUp(absRoot, curDir string, pruned *[]string) bool {
	entries, err := os.ReadDir(curDir)
	if err != nil {
		return false
	}

	remaining := 0
	for _, de := range entries {
		if isSymlinkOrReparse(de.Type()) {
			// Never follow or remove symlinks while pruning empty directories.
			remaining++
			continue
		}
		if !de.IsDir() {
			remaining++
			continue
		}

		childAbs := filepath.Clean(filepath.Join(curDir, de.Name()))
		if !isStrictlyWithinOSDir(absRoot, childAbs) {
			remaining++
			continue
		}

		if pruneEmptyStrmDirsBottomUp(absRoot, childAbs, pruned) {
			if rmErr := os.Remove(childAbs); rmErr == nil {
				if relOS, rErr := filepath.Rel(absRoot, childAbs); rErr == nil {
					*pruned = append(*pruned, filepath.ToSlash(filepath.Clean(relOS)))
				}
			} else {
				remaining++
			}
		} else {
			remaining++
		}
	}
	return remaining == 0
}

func (s *Server) handlePruneEmptyStrmDirs(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	sb, sbErr := s.resolveStrmSandbox(cfg)
	if sbErr != nil || !sb.exists {
		msg := "STRM 输出目录未配置或不存在"
		if sbErr != nil {
			msg = sbErr.Error()
		}
		writeError(w, http.StatusBadRequest, msg)
		return
	}

	prunedDirs := make([]string, 0)
	_ = pruneEmptyStrmDirsBottomUp(sb.absRoot, sb.absRoot, &prunedDirs)

	writeJSON(w, http.StatusOK, strmPruneEmptyDirsResponse{
		OK:          true,
		PrunedCount: len(prunedDirs),
		PrunedDirs:  prunedDirs,
	})
}
