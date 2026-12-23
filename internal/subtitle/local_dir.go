package subtitle

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultLocalDirCacheTTL = 10 * time.Minute
	maxLocalDirFiles        = 200000
)

var (
	ErrPathOutsideRoot = errors.New("local_dir: path outside configured directories")
	errLocalScanLimit  = errors.New("local_dir: scan limit reached")
)

type localSubEntry struct {
	locator  string // 文件绝对路径，或 "zipAbsPath::rawInnerEntry"
	display  string // 展示路径
	filename string // 字幕文件名（已解码 basename）
	lang     string
	format   string
	key      string
}

type localDirIndex struct {
	dirsKey   string
	fetchedAt time.Time
	byKey     map[string][]localSubEntry
	all       []localSubEntry
}

// LocalDirProvider 扫描本地/NAS 离线字幕目录（含直接字幕文件与一层 ZIP 压缩包内字幕），
// 按 WorkKey 建立内存倒排索引并提供带路径穿越防护的读取能力。
type LocalDirProvider struct {
	Dirs     []string
	CacheTTL time.Duration // 默认 10m

	mu    sync.RWMutex
	index *localDirIndex
}

// NewLocalDirProvider 创建 LocalDirProvider。
func NewLocalDirProvider(dirs []string) *LocalDirProvider {
	return &LocalDirProvider{
		Dirs:     append([]string(nil), dirs...),
		CacheTTL: defaultLocalDirCacheTTL,
	}
}

func (p *LocalDirProvider) Name() string { return "local_dir" }

// ClearCache 清空已缓存的目录索引。
func (p *LocalDirProvider) ClearCache() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.index = nil
}

func (p *LocalDirProvider) cacheTTL() time.Duration {
	if p.CacheTTL > 0 {
		return p.CacheTTL
	}
	return defaultLocalDirCacheTTL
}

func dirsFingerprint(dirs []string) string {
	clean := make([]string, 0, len(dirs))
	for _, d := range dirs {
		if t := strings.TrimSpace(d); t != "" {
			clean = append(clean, filepath.Clean(t))
		}
	}
	return strings.Join(clean, "\x00")
}

func isWithinDir(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func (p *LocalDirProvider) scanZipEntries(zipAbs, relZip string, idx *localDirIndex, scanned *int) {
	zr, err := zip.OpenReader(zipAbs)
	if err != nil {
		return
	}
	defer zr.Close()

	zipNorm := strings.ReplaceAll(relZip, `\`, "/")
	zipBase := baseName(zipNorm)
	zipKey, _, _, zipCoded := analyzeFile(zipBase)

	limit := len(zr.File)
	if limit > maxZipEntries {
		limit = maxZipEntries
	}
	for i := 0; i < limit; i++ {
		if *scanned >= maxLocalDirFiles {
			return
		}
		f := zr.File[i]
		if f.FileInfo().IsDir() {
			continue
		}
		decoded := decodeZipEntryName(f.Name)
		normInner := strings.TrimPrefix(strings.ReplaceAll(decoded, `\`, "/"), "/")
		if isIgnoredZipPath(normInner) {
			continue
		}
		base := baseName(normInner)
		ext := extOf(base)
		if !archiveSubExts[ext] {
			continue
		}
		*scanned++

		key, _, _, coded := analyzeFile(base)
		if !coded {
			if k2, _, _, c2 := analyzeFile(strings.ReplaceAll(normInner, "/", " ")); c2 {
				key, coded = k2, true
			}
		}
		if !coded && zipCoded {
			key, coded = zipKey, true
		}
		if !coded {
			if k3, _, _, c3 := analyzeFile(strings.ReplaceAll(zipNorm, "/", " ")); c3 {
				key = k3
			}
		}

		lang := ParseSubtitleFile(base).Lang
		if lang == "" {
			lang = inferLangFromPath(normInner)
		}
		if lang == "" {
			lang = detectLangInText(base)
		}
		if lang == "" {
			lang = detectLangInText(zipBase)
		}
		if lang == "" {
			lang = inferLangFromPath(zipNorm)
		}

		ent := localSubEntry{
			locator:  zipAbs + "::" + f.Name,
			display:  zipNorm + "::" + normInner,
			filename: base,
			lang:     lang,
			format:   strings.TrimPrefix(ext, "."),
			key:      key,
		}
		if key != "" {
			idx.byKey[key] = append(idx.byKey[key], ent)
		}
		idx.all = append(idx.all, ent)
	}
}

func (p *LocalDirProvider) buildIndex(ctx context.Context) (*localDirIndex, error) {
	if len(p.Dirs) == 0 {
		return nil, errors.New("local_dir: no directories configured")
	}
	idx := &localDirIndex{
		dirsKey:   dirsFingerprint(p.Dirs),
		fetchedAt: time.Now(),
		byKey:     map[string][]localSubEntry{},
	}

	visitedDirs := map[string]bool{}
	scanned := 0
	var (
		firstErr error
		anyRoot  bool
	)

	for _, rawDir := range p.Dirs {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		dir := strings.TrimSpace(rawDir)
		if dir == "" {
			continue
		}
		absRoot, err := filepath.Abs(dir)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		realRoot, err := filepath.EvalSymlinks(absRoot)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		st, err := os.Stat(realRoot)
		if err != nil || !st.IsDir() {
			if firstErr == nil {
				if err != nil {
					firstErr = err
				} else {
					firstErr = fmt.Errorf("local_dir: %q is not a directory", dir)
				}
			}
			continue
		}
		anyRoot = true
		if visitedDirs[realRoot] {
			continue
		}

		werr := filepath.WalkDir(realRoot, func(curr string, d fs.DirEntry, walkErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if walkErr != nil {
				return nil
			}
			if scanned >= maxLocalDirFiles {
				return errLocalScanLimit
			}
			// 不跟随符号链接目录，防止符号链接循环与越权逃逸
			if d.Type()&fs.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if visitedDirs[curr] {
					return filepath.SkipDir
				}
				visitedDirs[curr] = true
				return nil
			}
			base := d.Name()
			if strings.HasPrefix(base, "._") || strings.EqualFold(base, ".DS_Store") {
				return nil
			}
			ext := extOf(base)
			if !archiveSubExts[ext] && ext != ".zip" {
				return nil
			}
			rel, rerr := filepath.Rel(realRoot, curr)
			if rerr != nil {
				rel = base
			}
			if ext == ".zip" {
				p.scanZipEntries(curr, rel, idx, &scanned)
				if scanned >= maxLocalDirFiles {
					return errLocalScanLimit
				}
				return nil
			}

			scanned++
			normRel := strings.ReplaceAll(rel, `\`, "/")
			key := entryWorkKey(normRel, base)
			lang := ParseSubtitleFile(base).Lang
			if lang == "" {
				lang = inferLangFromPath(normRel)
			}
			if lang == "" {
				lang = detectLangInText(base)
			}
			ent := localSubEntry{
				locator:  curr,
				display:  normRel,
				filename: base,
				lang:     lang,
				format:   strings.TrimPrefix(ext, "."),
				key:      key,
			}
			if key != "" {
				idx.byKey[key] = append(idx.byKey[key], ent)
			}
			idx.all = append(idx.all, ent)
			return nil
		})
		if werr != nil && !errors.Is(werr, errLocalScanLimit) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if firstErr == nil {
				firstErr = werr
			}
		}
		if scanned >= maxLocalDirFiles {
			break
		}
	}

	if !anyRoot {
		if firstErr != nil {
			return nil, fmt.Errorf("local_dir: %w", firstErr)
		}
		return nil, errors.New("local_dir: no accessible directories configured")
	}
	return idx, nil
}

func (p *LocalDirProvider) getIndex(ctx context.Context) (*localDirIndex, error) {
	fp := dirsFingerprint(p.Dirs)
	ttl := p.cacheTTL()

	p.mu.RLock()
	if p.index != nil && p.index.dirsKey == fp && time.Since(p.index.fetchedAt) < ttl {
		cached := p.index
		p.mu.RUnlock()
		return cached, nil
	}
	p.mu.RUnlock()

	idx, err := p.buildIndex(ctx)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.index = idx
	p.mu.Unlock()
	return idx, nil
}

func (p *LocalDirProvider) Search(ctx context.Context, q Query) ([]Result, error) {
	text := q.text()
	if text == "" {
		return nil, errors.New("local_dir: empty query")
	}
	idx, err := p.getIndex(ctx)
	if err != nil {
		return nil, err
	}

	keys, coded := queryLookupKeys(q)
	lowNeedle := strings.ToLower(text)

	var hits []localSubEntry
	seen := map[string]bool{}
	if coded {
		for _, k := range keys {
			for _, e := range idx.byKey[k] {
				if !seen[e.locator] {
					seen[e.locator] = true
					hits = append(hits, e)
				}
			}
		}
	} else {
		for _, e := range idx.all {
			if strings.Contains(strings.ToLower(e.display), lowNeedle) || strings.Contains(strings.ToLower(e.filename), lowNeedle) {
				hits = append(hits, e)
				if len(hits) >= 50 {
					break
				}
			}
		}
	}

	var out []Result
	for _, e := range hits {
		if !q.langWanted(e.lang) {
			continue
		}
		out = append(out, Result{
			Provider:    p.Name(),
			ID:          e.locator,
			Title:       e.display,
			Lang:        e.lang,
			Filename:    e.filename,
			DownloadURL: e.locator,
			Score:       scoreResult(q, e.display, e.filename, e.lang, 0),
			Format:      e.format,
		})
	}
	return out, nil
}

func (p *LocalDirProvider) validatePathInDirs(targetPath string) (string, error) {
	if len(p.Dirs) == 0 {
		return "", ErrPathOutsideRoot
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return "", ErrPathOutsideRoot
	}

	var roots [][2]string
	for _, rawDir := range p.Dirs {
		dir := strings.TrimSpace(rawDir)
		if dir == "" {
			continue
		}
		absRoot, aerr := filepath.Abs(dir)
		if aerr != nil {
			continue
		}
		realRoot, rerr := filepath.EvalSymlinks(absRoot)
		if rerr != nil {
			continue
		}
		roots = append(roots, [2]string{absRoot, realRoot})
	}
	if len(roots) == 0 {
		return "", ErrPathOutsideRoot
	}

	realTarget, err := filepath.EvalSymlinks(absTarget)
	if err != nil {
		// 文件不存在时，仅当路径确实落在配置目录内才返回 os.ErrNotExist，否则一律返回越权错误避免探测目录外文件存在性。
		if os.IsNotExist(err) {
			for _, rt := range roots {
				if isWithinDir(rt[0], absTarget) || isWithinDir(rt[1], absTarget) {
					return "", err
				}
			}
		}
		return "", ErrPathOutsideRoot
	}

	for _, rt := range roots {
		if isWithinDir(rt[1], realTarget) {
			return realTarget, nil
		}
	}
	return "", ErrPathOutsideRoot
}

func readLimitedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, errors.New("local_dir: target path is a directory")
	}
	if st.Size() > maxBytes {
		return nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

func readZipInnerEntry(zipPath, innerName string, maxBytes int64) ([]byte, string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrInvalidZip, err)
	}
	defer zr.Close()

	normWant := strings.TrimPrefix(strings.ReplaceAll(innerName, `\`, "/"), "/")
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		decoded := decodeZipEntryName(f.Name)
		normDecoded := strings.TrimPrefix(strings.ReplaceAll(decoded, `\`, "/"), "/")
		if f.Name != innerName && normDecoded != normWant {
			continue
		}
		if f.UncompressedSize64 > uint64(maxBytes) {
			return nil, "", ErrTooLarge
		}
		rc, err := f.Open()
		if err != nil {
			return nil, "", err
		}
		data, rerr := io.ReadAll(io.LimitReader(rc, maxBytes+1))
		_ = rc.Close()
		if rerr != nil {
			return nil, "", rerr
		}
		if int64(len(data)) > maxBytes {
			return nil, "", ErrTooLarge
		}
		return data, baseName(normDecoded), nil
	}
	return nil, "", fmt.Errorf("local_dir: entry %q not found in archive", innerName)
}

func (p *LocalDirProvider) Download(ctx context.Context, r Result) ([]byte, string, error) {
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	locator := strings.TrimSpace(r.DownloadURL)
	if locator == "" {
		locator = strings.TrimSpace(r.ID)
	}
	if locator == "" {
		return nil, "", errors.New("local_dir: empty subtitle path")
	}

	if sep := strings.Index(locator, "::"); sep > 0 {
		zipPath := locator[:sep]
		innerName := locator[sep+2:]
		safeZip, err := p.validatePathInDirs(zipPath)
		if err != nil {
			return nil, "", err
		}
		return readZipInnerEntry(safeZip, innerName, MaxSubtitleBytes)
	}

	safePath, err := p.validatePathInDirs(locator)
	if err != nil {
		return nil, "", err
	}
	data, err := readLimitedFile(safePath, MaxSubtitleBytes)
	if err != nil {
		return nil, "", err
	}
	name := r.Filename
	if name == "" {
		name = filepath.Base(safePath)
	}
	return data, name, nil
}
