package archive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/storage"
)

const (
	// MaxHardNestedDepth is the hard upper bound on recursive nested archive extraction to prevent archive bombs.
	MaxHardNestedDepth = 5
	envSevenZipBin     = "KURAKEEP_7Z_BIN"
)

var (
	ErrWrongPassword     = errors.New("压缩包需要密码或密码不正确")
	ErrBinaryMissing     = errors.New("未找到 7-Zip (7zz/7z) 解压程序")
	ErrInsufficientSpace = errors.New("临时解压目录可用磁盘空间不足")
	ErrUnsafeArchive     = errors.New("压缩包包含不安全的路径或符号链接")
)

// Package-level seams for deterministic testing without external binaries.
var (
	execCommandContext             = exec.CommandContext
	findBinaryFunc                 = FindBinary
	freeSpaceFunc                  = FreeSpaceBytes
	extractArchiveFunc             = ExtractArchive
	extractArchiveWithProgressFunc = ExtractArchiveWithProgress
)

// ExtractProgressFunc receives structured live extraction progress updates from 7-Zip.
// percent is 0..100 when hasPercent is true; currentFile is optional and contains the
// archive entry path reported by `7zz -bsp1` when available.
type ExtractProgressFunc func(percent int, hasPercent bool, msg string, currentFile string)

// Capabilities reports local 7-Zip availability, temp directory free space, and extraction settings.
type Capabilities struct {
	Available      bool   `json:"available"`
	Binary         string `json:"binary,omitempty"`
	Version        string `json:"version,omitempty"`
	TempDir        string `json:"temp_dir"`
	FreeBytes      uint64 `json:"free_bytes"`
	PasswordsCount int    `json:"passwords_count"`
	MaxNestedDepth int    `json:"max_nested_depth"`
	Error          string `json:"error,omitempty"`
}

// FindBinary locates an available 7zz / 7zzs / 7z binary and returns its path and version banner.
// Supports KURAKEEP_7Z_BIN override and common Windows/Unix installation paths.
func FindBinary() (string, string, error) {
	if envBin := strings.TrimSpace(os.Getenv(envSevenZipBin)); envBin != "" {
		resolved, err := resolveBinaryPath(envBin)
		if err != nil {
			return "", "", fmt.Errorf("%w: %s (%v)", ErrBinaryMissing, envBin, err)
		}
		ver, err := probeBinaryVersion(resolved)
		if err != nil {
			return "", "", fmt.Errorf("%w: %s (%v)", ErrBinaryMissing, resolved, err)
		}
		return resolved, ver, nil
	}

	candidates := make([]string, 0, 12)
	seen := make(map[string]struct{}, 12)
	addCandidate := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		key := p
		if runtime.GOOS == "windows" {
			key = strings.ToLower(p)
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		candidates = append(candidates, p)
	}

	for _, name := range []string{"7zz", "7zzs", "7z"} {
		if p, err := exec.LookPath(name); err == nil {
			addCandidate(p)
		}
	}

	if runtime.GOOS == "windows" {
		winCandidates := []string{
			`C:\Program Files\7-Zip\7z.exe`,
			`C:\Program Files (x86)\7-Zip\7z.exe`,
		}
		for _, envName := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
			if base := strings.TrimSpace(os.Getenv(envName)); base != "" {
				winCandidates = append(winCandidates, filepath.Join(base, "7-Zip", "7z.exe"))
			}
		}
		if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
			winCandidates = append(winCandidates, filepath.Join(localApp, "Programs", "7-Zip", "7z.exe"))
		}
		for _, p := range winCandidates {
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				addCandidate(p)
			}
		}
	} else {
		for _, p := range []string{"/usr/local/bin/7zz", "/usr/local/bin/7zzs", "/usr/bin/7zz", "/usr/bin/7z"} {
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				addCandidate(p)
			}
		}
	}

	for _, cand := range candidates {
		if ver, err := probeBinaryVersion(cand); err == nil {
			return cand, ver, nil
		}
	}
	return "", "", ErrBinaryMissing
}

func resolveBinaryPath(raw string) (string, error) {
	if strings.ContainsAny(raw, `/\`) {
		abs, err := filepath.Abs(raw)
		if err != nil {
			return "", err
		}
		info, err := os.Stat(abs)
		if err != nil {
			return "", err
		}
		if info.IsDir() {
			return "", fmt.Errorf("目标路径是目录: %s", abs)
		}
		return abs, nil
	}
	return exec.LookPath(raw)
}

func probeBinaryVersion(binPath string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := execCommandContext(ctx, binPath, "i")
	cmd.Stdin = nil
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return trimmed, nil
		}
	}
	return "7-Zip", nil
}

// InspectCapabilities checks 7-Zip availability, free disk space at tempDir, and effective extraction settings.
func InspectCapabilities(tempDir string, passwords []string, maxNested int) Capabilities {
	caps := Capabilities{
		TempDir:        strings.TrimSpace(tempDir),
		PasswordsCount: countUniqueNonEmptyPasswords(passwords),
		MaxNestedDepth: clampNestedDepth(maxNested),
	}
	if caps.TempDir != "" {
		if free, err := freeSpaceFunc(caps.TempDir); err == nil {
			caps.FreeBytes = free
		}
	}
	bin, ver, err := findBinaryFunc()
	if err != nil {
		caps.Available = false
		caps.Error = err.Error()
		return caps
	}
	caps.Available = true
	caps.Binary = bin
	caps.Version = ver
	return caps
}

func countUniqueNonEmptyPasswords(passwords []string) int {
	seen := make(map[string]struct{}, len(passwords))
	for _, p := range passwords {
		if p == "" {
			continue
		}
		seen[p] = struct{}{}
	}
	return len(seen)
}

func clampNestedDepth(depth int) int {
	if depth < 0 {
		return 0
	}
	if depth > MaxHardNestedDepth {
		return MaxHardNestedDepth
	}
	return depth
}

func dedupePasswordCandidates(passwords []string) []string {
	if len(passwords) == 0 {
		return []string{""}
	}
	out := make([]string, 0, len(passwords)+1)
	seen := make(map[string]struct{}, len(passwords)+1)
	hasEmpty := false
	for _, pw := range passwords {
		if _, ok := seen[pw]; ok {
			continue
		}
		seen[pw] = struct{}{}
		if pw == "" {
			hasEmpty = true
		}
		out = append(out, pw)
	}
	if !hasEmpty {
		out = append(out, "")
	}
	return out
}

// ExtractArchive safely inspects and extracts archivePath into outDir using binPath (7zz/7z).
// It guards against Zip Slip path traversal and symlinks, tries candidate passwords without double-scanning
// large archives on the happy path, respects ctx cancellation, and optionally extracts nested archives up to
// maxNestedDepth (capped at MaxHardNestedDepth).
func ExtractArchive(
	ctx context.Context,
	binPath, archivePath, outDir string,
	passwords []string,
	maxNestedDepth int,
	onProgress func(msg string),
) (usedPassword string, err error) {
	var wrapped ExtractProgressFunc
	if onProgress != nil {
		wrapped = func(_ int, _ bool, msg string, _ string) {
			if msg != "" {
				onProgress(msg)
			}
		}
	}
	return ExtractArchiveWithProgress(ctx, binPath, archivePath, outDir, passwords, maxNestedDepth, wrapped)
}

// ExtractArchiveWithProgress safely inspects and extracts archivePath into outDir using binPath (7zz/7z)
// while streaming live percentage and active-file progress parsed from `7zz -bsp1`.
func ExtractArchiveWithProgress(
	ctx context.Context,
	binPath, archivePath, outDir string,
	passwords []string,
	maxNestedDepth int,
	onProgress ExtractProgressFunc,
) (usedPassword string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(binPath) == "" {
		return "", ErrBinaryMissing
	}
	if strings.TrimSpace(archivePath) == "" {
		return "", errors.New("压缩包路径为空")
	}
	if strings.TrimSpace(outDir) == "" {
		return "", errors.New("输出目录为空")
	}

	depth := clampNestedDepth(maxNestedDepth)
	candidates := dedupePasswordCandidates(passwords)

	usedPw, err := extractSingleArchive(ctx, binPath, archivePath, outDir, candidates, onProgress)
	if err != nil {
		return "", err
	}

	if depth > 0 {
		nestedPasswords := candidates
		if usedPw != "" {
			nestedPasswords = dedupePasswordCandidates(append([]string{usedPw}, candidates...))
		}
		if err := extractNestedArchives(ctx, binPath, outDir, nestedPasswords, depth, onProgress); err != nil {
			return usedPw, err
		}
		if err := sanitizeExtractedDir(outDir); err != nil {
			return usedPw, err
		}
	}

	return usedPw, nil
}

func extractSingleArchive(
	ctx context.Context,
	binPath, archivePath, outDir string,
	candidates []string,
	onProgress ExtractProgressFunc,
) (string, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", fmt.Errorf("创建解压输出目录失败: %w", err)
	}

	sawWrongPassword := false
	archiveBase := filepath.Base(archivePath)

	for idx, pw := range candidates {
		if err := ctx.Err(); err != nil {
			return "", err
		}

		// 1. Fast header inspection + Zip Slip / symlink pre-flight check via `7zz l -slt`.
		listOut, listErr := runSevenZip(ctx, binPath, "l", "-slt", "-y", "-sccUTF-8", "-p"+pw, "--", archivePath)
		if listErr != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if isWrongPasswordOutput(listOut) {
				sawWrongPassword = true
				continue
			}
			return "", fmt.Errorf("校验压缩包 %s 失败: %s", archiveBase, compactCmdOutput(listOut, listErr))
		}

		if err := validateSLTListing(listOut); err != nil {
			return "", err
		}

		if onProgress != nil {
			if idx == 0 {
				onProgress(0, true, fmt.Sprintf("正在解压 %s...", archiveBase), "")
			} else {
				onProgress(0, true, fmt.Sprintf("正在尝试第 %d 个密码解压 %s...", idx+1, archiveBase), "")
			}
		}

		// 2. Direct single-pass extraction via `7zz x -bsp1` with live streaming progress parsing.
		// For archives with unencrypted headers (e.g. standard ZIP/RAR), `7zz l` succeeds but `7zz x`
		// detects a wrong password; on wrong password we wipe outDir and immediately try the next candidate.
		lastPct := -1
		lastFile := ""
		var lastEmit time.Time
		onSegment := func(seg string) {
			if onProgress == nil {
				return
			}
			pct, currentFile, ok := parseSevenZipProgressLine(seg)
			if !ok {
				return
			}
			now := time.Now()
			pctChanged := pct != lastPct
			intervalReached := lastEmit.IsZero() || now.Sub(lastEmit) >= progressEmitInterval
			if !pctChanged && !(intervalReached && (currentFile != lastFile || pct == 100)) {
				return
			}
			lastPct = pct
			if currentFile != "" {
				lastFile = currentFile
			}
			lastEmit = now

			var msg string
			if currentFile != "" {
				baseName := path.Base(strings.ReplaceAll(currentFile, `\`, "/"))
				if baseName == "" || baseName == "." || baseName == "/" {
					baseName = currentFile
				}
				msg = fmt.Sprintf("正在解压 (%d%%): %s", pct, baseName)
			} else {
				msg = fmt.Sprintf("正在解压 %s (%d%%)...", archiveBase, pct)
			}
			onProgress(pct, true, msg, currentFile)
		}

		extractOut, extractErr := runSevenZipStreaming(
			ctx,
			binPath,
			[]string{"x", "-y", "-bsp1", "-bb0", "-sccUTF-8", "-o" + outDir, "-p" + pw, "--", archivePath},
			onSegment,
		)
		if extractErr != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if isWrongPasswordOutput(extractOut) {
				sawWrongPassword = true
				_ = clearDir(outDir)
				continue
			}
			return "", fmt.Errorf("解压 %s 失败: %s", archiveBase, compactCmdOutput(extractOut, extractErr))
		}

		// 3. Post-extraction containment and symlink scrub.
		if err := sanitizeExtractedDir(outDir); err != nil {
			return "", err
		}
		return pw, nil
	}

	if sawWrongPassword {
		return "", ErrWrongPassword
	}
	return "", fmt.Errorf("解压 %s 失败", archiveBase)
}

func runSevenZip(ctx context.Context, binPath string, args ...string) (string, error) {
	cmd := execCommandContext(ctx, binPath, args...)
	cmd.Stdin = bytes.NewReader(nil)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func runSevenZipStreaming(
	ctx context.Context,
	binPath string,
	args []string,
	onSegment func(string),
) (string, error) {
	cmd := execCommandContext(ctx, binPath, args...)
	cmd.Stdin = bytes.NewReader(nil)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}

	if err := cmd.Start(); err != nil {
		return "", err
	}

	const maxStreamBufBytes = 1 << 20 // 1 MB per stream cap to prevent unbounded memory growth
	var stdoutBuf, stderrBuf bytes.Buffer
	appendCapped := func(dst *bytes.Buffer, chunk []byte) {
		if dst.Len() >= maxStreamBufBytes {
			return
		}
		remain := maxStreamBufBytes - dst.Len()
		if len(chunk) > remain {
			dst.Write(chunk[:remain])
		} else {
			dst.Write(chunk)
		}
	}

	var segMu sync.Mutex
	handleSeg := func(s string) {
		if onSegment == nil {
			return
		}
		segMu.Lock()
		onSegment(s)
		segMu.Unlock()
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		scanStreamSegments(stdout, func(chunk []byte) {
			appendCapped(&stdoutBuf, chunk)
		}, handleSeg)
	}()
	go func() {
		defer wg.Done()
		scanStreamSegments(stderr, func(chunk []byte) {
			appendCapped(&stderrBuf, chunk)
		}, handleSeg)
	}()

	wg.Wait()
	waitErr := cmd.Wait()

	switch {
	case stdoutBuf.Len() == 0:
		return stderrBuf.String(), waitErr
	case stderrBuf.Len() == 0:
		return stdoutBuf.String(), waitErr
	default:
		return stdoutBuf.String() + "\n" + stderrBuf.String(), waitErr
	}
}

func scanStreamSegments(r io.Reader, onRaw func([]byte), onSegment func(string)) {
	buf := make([]byte, 4096)
	var seg []byte
	const maxSegLen = 8192

	flush := func() {
		if len(seg) == 0 {
			return
		}
		s := string(seg)
		seg = seg[:0]
		if onSegment != nil && strings.TrimSpace(s) != "" {
			onSegment(s)
		}
	}

	for {
		n, err := r.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if onRaw != nil {
				onRaw(chunk)
			}
			for _, b := range chunk {
				if b == '\r' || b == '\n' || b == '\b' {
					flush()
					continue
				}
				if len(seg) < maxSegLen {
					seg = append(seg, b)
				}
			}
		}
		if err != nil {
			break
		}
	}
	flush()
}

// parseSevenZipProgressLine parses progress fragments emitted by `7zz x -bsp1`, such as
// "  0%", " 42% 1 - foo.mp4", " 85% - dir/bar.mkv", "100%", or backspace-overwritten frames.
func parseSevenZipProgressLine(line string) (percent int, currentFile string, ok bool) {
	if line == "" {
		return 0, "", false
	}
	segments := strings.FieldsFunc(line, func(r rune) bool {
		return r == '\r' || r == '\n' || r == '\b'
	})
	for i := len(segments) - 1; i >= 0; i-- {
		if pct, file, matched := parseSingleSevenZipProgressSegment(segments[i]); matched {
			return pct, file, true
		}
	}
	return 0, "", false
}

func parseSingleSevenZipProgressSegment(seg string) (int, string, bool) {
	s := strings.TrimSpace(seg)
	if s == "" {
		return 0, "", false
	}
	pctIdx := strings.IndexByte(s, '%')
	if pctIdx <= 0 || pctIdx > 3 {
		return 0, "", false
	}
	pct := 0
	for i := 0; i < pctIdx; i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, "", false
		}
		pct = pct*10 + int(c-'0')
	}
	if pct < 0 || pct > 100 {
		return 0, "", false
	}

	rest := strings.TrimSpace(s[pctIdx+1:])
	if rest == "" {
		return pct, "", true
	}

	// Optional extracted-file count directly after "%", e.g. "1 - foo.mp4" or "12".
	if rest[0] >= '0' && rest[0] <= '9' {
		j := 0
		for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
			j++
		}
		if j < len(rest) && rest[j] != ' ' && rest[j] != '\t' {
			return 0, "", false
		}
		rest = strings.TrimSpace(rest[j:])
		if rest == "" {
			return pct, "", true
		}
	}

	if rest == "-" {
		return pct, "", true
	}
	if strings.HasPrefix(rest, "- ") || strings.HasPrefix(rest, "-\t") {
		file := strings.TrimSpace(rest[1:])
		file = strings.ReplaceAll(file, "\b", "")
		return pct, file, true
	}
	return 0, "", false
}

func isWrongPasswordOutput(output string) bool {
	lower := strings.ToLower(output)
	markers := []string{
		"wrong password",
		"can not open encrypted archive",
		"cannot open encrypted archive",
		"data error in encrypted file",
		"crc failed in encrypted file",
		"enter password",
		"encrypted archive",
	}
	for _, m := range markers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func compactCmdOutput(output string, err error) string {
	normalized := strings.ReplaceAll(strings.ReplaceAll(output, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(normalized, "\n")
	var interesting []string
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.Contains(lower, "error") || strings.Contains(lower, "cannot") || strings.Contains(lower, "can not") || strings.Contains(lower, "missing") {
			interesting = append(interesting, line)
		}
	}
	if len(interesting) > 0 {
		if len(interesting) > 3 {
			interesting = interesting[:3]
		}
		return strings.Join(interesting, "; ")
	}
	trimmed := strings.TrimSpace(output)
	if trimmed != "" {
		if len(trimmed) > 300 {
			trimmed = trimmed[len(trimmed)-300:]
		}
		return trimmed
	}
	if err != nil {
		return err.Error()
	}
	return "unknown error"
}

// validateSLTListing parses `7zz l -slt` output and rejects path traversal (Zip Slip),
// absolute paths, and symlinks before extraction begins.
func validateSLTListing(output string) error {
	normalized := strings.ReplaceAll(output, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	inEntries := false
	var currentPath string
	checkEntry := func(p string) error {
		if p == "" {
			return nil
		}
		if err := validateArchiveEntryPath(p); err != nil {
			return err
		}
		return nil
	}

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if !inEntries {
			if strings.HasPrefix(line, "----------") {
				inEntries = true
			}
			continue
		}
		if line == "" {
			if err := checkEntry(currentPath); err != nil {
				return err
			}
			currentPath = ""
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		switch strings.ToLower(key) {
		case "path":
			currentPath = val
			if err := validateArchiveEntryPath(val); err != nil {
				return err
			}
		case "symbolic link":
			if val != "" {
				return fmt.Errorf("%w: 拒绝解压符号链接 (%s -> %s)", ErrUnsafeArchive, currentPath, val)
			}
		case "hard link":
			if val != "" {
				if err := validateArchiveEntryPath(val); err != nil {
					return fmt.Errorf("%w: 拒绝不安全的硬链接 (%s -> %s)", ErrUnsafeArchive, currentPath, val)
				}
			}
		case "mode":
			if isSymlinkMode(val) {
				return fmt.Errorf("%w: 拒绝解压符号链接条目 (%s, Mode=%s)", ErrUnsafeArchive, currentPath, val)
			}
		case "attributes":
			if isSymlinkAttributes(val) {
				return fmt.Errorf("%w: 拒绝解压符号链接条目 (%s, Attributes=%s)", ErrUnsafeArchive, currentPath, val)
			}
		}
	}
	return checkEntry(currentPath)
}

func validateArchiveEntryPath(raw string) error {
	if strings.ContainsRune(raw, 0) {
		return fmt.Errorf("%w: 包含非法空字符路径", ErrUnsafeArchive)
	}
	p := strings.ReplaceAll(raw, `\`, "/")
	if strings.HasPrefix(p, "/") {
		return fmt.Errorf("%w: 拒绝绝对路径条目 (%s)", ErrUnsafeArchive, raw)
	}
	// Reject Windows drive-letter paths such as "C:/foo" or "C:foo".
	if len(p) >= 2 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' {
		return fmt.Errorf("%w: 拒绝带盘符的路径条目 (%s)", ErrUnsafeArchive, raw)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return fmt.Errorf("%w: 拒绝路径穿越条目 (%s)", ErrUnsafeArchive, raw)
		}
	}
	return nil
}

func isSymlinkMode(mode string) bool {
	m := strings.TrimSpace(mode)
	return len(m) > 0 && (m[0] == 'l' || m[0] == 'L')
}

func isSymlinkAttributes(attr string) bool {
	s := strings.TrimSpace(attr)
	if s == "" {
		return false
	}
	fields := strings.Fields(s)
	for i, f := range fields {
		// Unix permission string inside 7z Attributes (e.g. "A_ lrwxrwxrwx" or "lrwxrwxrwx").
		if len(f) == 10 && (f[0] == 'l' || f[0] == 'L') {
			return true
		}
		// Windows attribute flags before Unix mode (e.g. "L", "AL", "L_").
		if i == 0 && len(f) <= 6 {
			clean := strings.TrimRight(f, "_")
			if strings.ContainsRune(clean, 'L') {
				return true
			}
		}
	}
	return false
}

// sanitizeExtractedDir removes any unexpected symlinks inside outDir and verifies every remaining
// file's real path resolves strictly inside outDir.
func sanitizeExtractedDir(outDir string) error {
	realRoot, err := filepath.EvalSymlinks(outDir)
	if err != nil {
		return fmt.Errorf("校验解压输出目录失败: %w", err)
	}
	realRoot = filepath.Clean(realRoot)

	var symlinks []string
	var escapeErr error
	err = filepath.WalkDir(outDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == outDir {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			symlinks = append(symlinks, p)
			return nil
		}
		realPath, err := filepath.EvalSymlinks(p)
		if err != nil {
			return err
		}
		realPath = filepath.Clean(realPath)
		if !isPathWithinRoot(realRoot, realPath) {
			escapeErr = fmt.Errorf("%w: 解压文件路径逃逸出目标目录 (%s)", ErrUnsafeArchive, p)
			return escapeErr
		}
		return nil
	})
	for _, sym := range symlinks {
		_ = os.Remove(sym)
	}
	if escapeErr != nil {
		return escapeErr
	}
	return err
}

func isPathWithinRoot(realRoot, realPath string) bool {
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func clearDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func extractNestedArchives(
	ctx context.Context,
	binPath, rootDir string,
	passwords []string,
	remainingDepth int,
	onProgress ExtractProgressFunc,
) error {
	if remainingDepth <= 0 {
		return nil
	}

	// Collect archive files grouped by their parent directory so multi-volume nested archives
	// are extracted once via their primary volume.
	dirFiles := make(map[string][]storage.Entry)
	err := filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if IsArchiveName(d.Name()) {
			parent := filepath.Dir(p)
			info, _ := d.Info()
			var size int64
			if info != nil {
				size = info.Size()
			}
			dirFiles[parent] = append(dirFiles[parent], storage.Entry{
				ID:    p,
				Name:  d.Name(),
				IsDir: false,
				Size:  size,
			})
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(dirFiles) == 0 {
		return nil
	}

	for parentDir, entries := range dirFiles {
		groups := GroupArchives(entries)
		for _, g := range groups {
			if err := ctx.Err(); err != nil {
				return err
			}
			subDir := uniqueLocalSubdir(parentDir, g.BaseName)
			if onProgress != nil {
				onProgress(0, false, fmt.Sprintf("正在递归解压内层压缩包 %s...", g.Primary.Name), "")
			}
			usedPw, err := extractSingleArchive(ctx, binPath, g.Primary.ID, subDir, passwords, onProgress)
			if err != nil {
				return fmt.Errorf("解压内层压缩包 %s 失败: %w", g.Primary.Name, err)
			}
			for _, vol := range g.Volumes {
				_ = os.Remove(vol.ID)
			}
			nextPasswords := passwords
			if usedPw != "" {
				nextPasswords = dedupePasswordCandidates(append([]string{usedPw}, passwords...))
			}
			if err := extractNestedArchives(ctx, binPath, subDir, nextPasswords, remainingDepth-1, onProgress); err != nil {
				return err
			}
		}
	}
	return nil
}

func uniqueLocalSubdir(parentDir, baseName string) string {
	clean := cleanBaseName(baseName)
	candidate := filepath.Join(parentDir, clean)
	if _, err := os.Lstat(candidate); os.IsNotExist(err) {
		return candidate
	}
	for i := 1; i < 1000; i++ {
		alt := filepath.Join(parentDir, fmt.Sprintf("%s_%d", clean, i))
		if _, err := os.Lstat(alt); os.IsNotExist(err) {
			return alt
		}
	}
	return filepath.Join(parentDir, fmt.Sprintf("%s_%d", clean, time.Now().UnixNano()))
}
