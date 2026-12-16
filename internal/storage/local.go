package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// ErrPathEscapesRoot is returned when a path would resolve outside the LocalClient root.
var ErrPathEscapesRoot = errors.New("路径越界: 拒绝访问本地根目录之外的位置")

// ErrCrossDevice is returned by LocalClient.LinkFile when a hardlink would span filesystems/volumes.
var ErrCrossDevice = errors.New("跨文件系统无法创建硬链接")

// LocalClient implements Client (+ FileAccessClient, FileUploadClient, FileCopyClient, FileLinkClient,
// FileReplaceClient) on a local directory tree. Entry IDs are slash-separated paths relative to root
// ("/" is the root itself), mirroring the CloudDrive2 path-ID convention.
type LocalClient struct {
	root     string // absolute, cleaned
	realRoot string // root with symlinks resolved
}

// OSPathResolver is optionally implemented by storage clients backed by a local filesystem
// to resolve a storage ID or path reference into an absolute OS filesystem path.
type OSPathResolver interface {
	ResolveOSPath(idOrPath string) (string, bool)
}

var (
	_ Client             = (*LocalClient)(nil)
	_ FileAccessClient   = (*LocalClient)(nil)
	_ FileUploadClient   = (*LocalClient)(nil)
	_ FileCopyClient     = (*LocalClient)(nil)
	_ FileLinkClient     = (*LocalClient)(nil)
	_ FileReplaceClient  = (*LocalClient)(nil)
	_ OSPathResolver     = (*LocalClient)(nil)
	_ SafeDeleteClient   = (*LocalClient)(nil)
	_ InstanceIDProvider = (*LocalClient)(nil)
)

// StorageInstanceID returns "local:" + the cleaned, slash-normalized real (symlink-resolved) root.
func (c *LocalClient) StorageInstanceID() string {
	if c == nil {
		return ""
	}
	root := c.realRoot
	if root == "" {
		root = c.root
	}
	root = filepath.ToSlash(filepath.Clean(root))
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
	}
	return "local:" + root
}

// DeleteFile removes exactly one non-directory entry (regular file or symlink itself). Directories are refused.
func (c *LocalClient) DeleteFile(ctx context.Context, id string, pacer *Pacer, what string) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	rel, abs, err := c.resolve(id, false)
	if err != nil {
		return err
	}
	if rel == "/" {
		return &StopRunError{Message: "拒绝删除本地根目录"}
	}
	st, err := os.Lstat(abs)
	if err != nil {
		return localOpErr("本地删除文件失败: "+rel, err)
	}
	if st.IsDir() {
		return fmt.Errorf("本地删除文件失败 (%s): %w", rel, ErrIsDirectory)
	}
	label := strings.TrimSpace(what)
	if label == "" {
		label = "删除文件: " + path.Base(rel)
	}
	if err := pacer.Act(ctx, label); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	// Re-check right before removal: never remove a directory that replaced the file meanwhile.
	if st2, err := os.Lstat(abs); err != nil {
		return localOpErr("本地删除文件失败: "+rel, err)
	} else if st2.IsDir() {
		return fmt.Errorf("本地删除文件失败 (%s): %w", rel, ErrIsDirectory)
	} else if !os.SameFile(st, st2) || st.Size() != st2.Size() || !st.ModTime().Equal(st2.ModTime()) {
		return fmt.Errorf("文件 %s 在删除前已变化，已保留", rel)
	}
	if err := os.Remove(abs); err != nil {
		return localOpErr("本地删除文件失败: "+rel, err)
	}
	return nil
}

// DeleteEmptyDir removes a directory only if it is empty, via a single atomic os.Remove (never RemoveAll).
func (c *LocalClient) DeleteEmptyDir(ctx context.Context, id string, pacer *Pacer, what string) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	rel, abs, err := c.resolve(id, false)
	if err != nil {
		return err
	}
	if rel == "/" || filepath.Clean(abs) == filepath.Clean(c.root) || (c.realRoot != "" && filepath.Clean(abs) == filepath.Clean(c.realRoot)) {
		return &StopRunError{Message: "拒绝删除本地根目录"}
	}
	st, err := os.Lstat(abs)
	if err != nil {
		return localOpErr("本地删除目录失败: "+rel, err)
	}
	if !st.IsDir() {
		return fmt.Errorf("本地删除目录失败 (%s): %w", rel, ErrNotDirectory)
	}
	label := strings.TrimSpace(what)
	if label == "" {
		label = "删除空目录: " + path.Base(rel)
	}
	if err := pacer.Act(ctx, label); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	if current, err := os.Lstat(abs); err != nil {
		return localOpErr("本地删除目录失败: "+rel, err)
	} else if !current.IsDir() || !os.SameFile(st, current) {
		return fmt.Errorf("本地删除目录失败 (%s): %w", rel, ErrNotDirectory)
	}
	if err := os.Remove(abs); err != nil {
		if des, rerr := os.ReadDir(abs); rerr == nil && len(des) > 0 {
			return fmt.Errorf("本地删除目录失败 (%s): %w", rel, ErrDirNotEmpty)
		}
		return localOpErr("本地删除目录失败: "+rel, err)
	}
	return nil
}

// NewLocalClient creates a client confined to root. The directory must already exist.
func NewLocalClient(root string) (*LocalClient, error) {
	r := strings.TrimSpace(root)
	if r == "" {
		return nil, &StopRunError{Message: "本地存储根目录不能为空"}
	}
	abs, err := filepath.Abs(r)
	if err != nil {
		return nil, &StopRunError{Message: "解析本地存储根目录失败", Err: err}
	}
	st, err := os.Stat(abs)
	if err != nil {
		return nil, &StopRunError{Message: "本地存储根目录不可用: " + abs, Err: err}
	}
	if !st.IsDir() {
		return nil, &StopRunError{Message: "本地存储根目录不是目录: " + abs}
	}
	realRoot, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, &StopRunError{Message: "解析本地存储根目录失败", Err: err}
	}
	return &LocalClient{root: abs, realRoot: realRoot}, nil
}

// Root returns the absolute root directory.
func (c *LocalClient) Root() string { return c.root }

// ResolveOSPath translates a LocalClient storage ID or path into a verified OS path under root.
func (c *LocalClient) ResolveOSPath(idOrPath string) (string, bool) {
	if c == nil || c.root == "" || strings.TrimSpace(idOrPath) == "" {
		return "", false
	}
	_, abs, err := c.resolve(idOrPath, true)
	if err != nil {
		return "", false
	}
	return abs, true
}

// BackendName returns "local".
func (c *LocalClient) BackendName() string { return backendLocalName }

// TestConnection verifies the root is still an accessible directory.
func (c *LocalClient) TestConnection(ctx context.Context) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.root == "" {
		return &StopRunError{Message: "本地存储未初始化"}
	}
	st, err := os.Stat(c.root)
	if err != nil {
		return wrapStopRun("本地存储根目录不可访问", err)
	}
	if !st.IsDir() {
		return &StopRunError{Message: "本地存储根目录不是目录"}
	}
	return nil
}

// cleanRel converts an ID/reference into a clean "/a/b" relative path, rejecting any ".." segment.
// Absolute OS paths located under root are accepted and converted.
func (c *LocalClient) cleanRel(ref string) (string, error) {
	s := strings.TrimSpace(ref)
	if s == "" {
		return "/", nil
	}
	if filepath.IsAbs(s) {
		cleanOS := filepath.Clean(s)
		if isUnderOS(c.root, cleanOS) {
			rel, err := filepath.Rel(c.root, cleanOS)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("%w: %s", ErrPathEscapesRoot, ref)
			}
			s = filepath.ToSlash(rel)
			if s == "." {
				return "/", nil
			}
		} else if filepath.VolumeName(s) != "" || c.isOutsideOSAbsPath(cleanOS) {
			return "", fmt.Errorf("%w: %s", ErrPathEscapesRoot, ref)
		}
	}
	s = strings.ReplaceAll(s, `\`, "/")
	if strings.ContainsRune(s, 0) {
		return "", fmt.Errorf("%w: 非法字符", ErrPathEscapesRoot)
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: %s", ErrPathEscapesRoot, ref)
		}
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	cleaned := path.Clean(s)
	if cleaned == "." {
		return "/", nil
	}
	return cleaned, nil
}

// isOutsideOSAbsPath rejects host OS paths outside c.root on POSIX systems (where virtual
// root-relative IDs like "/movies" also begin with "/") without blocking virtual IDs.
func (c *LocalClient) isOutsideOSAbsPath(cleanOS string) bool {
	if cleanOS == "/" || c.root == "/" {
		return false
	}
	relPart := strings.TrimPrefix(cleanOS, string(filepath.Separator))
	if _, err := os.Lstat(filepath.Join(c.root, relPart)); err == nil {
		return false
	}
	if isUnderOS(cleanOS, c.root) || (c.realRoot != "" && isUnderOS(cleanOS, c.realRoot)) {
		return true
	}
	for _, root := range []string{c.root, c.realRoot} {
		if root == "" {
			continue
		}
		if parent := filepath.Dir(root); parent != "/" && parent != root && isUnderOS(parent, cleanOS) {
			return true
		}
	}
	if strings.ContainsRune(relPart, filepath.Separator) {
		if _, err := os.Lstat(cleanOS); err == nil {
			return true
		}
	}
	return false
}

func isUnderOS(root, p string) bool {
	rel, err := filepath.Rel(root, filepath.Clean(p))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolve maps an ID to an absolute path guaranteed to stay inside root, including after symlink resolution.
// When followLeaf is false the final element is not resolved (so links themselves can be renamed/deleted).
func (c *LocalClient) resolve(ref string, followLeaf bool) (rel, abs string, err error) {
	if c == nil || c.root == "" {
		return "", "", &StopRunError{Message: "本地存储未初始化"}
	}
	rel, err = c.cleanRel(ref)
	if err != nil {
		return "", "", err
	}
	abs = filepath.Join(c.root, filepath.FromSlash(strings.TrimPrefix(rel, "/")))
	if rel == "/" {
		return rel, abs, nil
	}
	check := abs
	if !followLeaf {
		check = filepath.Dir(abs)
	}
	if err := c.ensureInsideReal(check); err != nil {
		return "", "", err
	}
	return rel, abs, nil
}

// ensureInsideReal resolves symlinks on the deepest existing ancestor of p and checks containment in realRoot.
func (c *LocalClient) ensureInsideReal(p string) error {
	cur := p
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			if real != c.realRoot && !isUnderOS(c.realRoot, real) {
				return fmt.Errorf("%w: %s", ErrPathEscapesRoot, p)
			}
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return fmt.Errorf("%w: %s", ErrPathEscapesRoot, p)
		}
		cur = parent
	}
}

func (c *LocalClient) relOf(abs string) string {
	rel, err := filepath.Rel(c.root, abs)
	if err != nil || rel == "." {
		return "/"
	}
	return "/" + filepath.ToSlash(rel)
}

func validLeafName(name string) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" || n == "." || n == ".." || strings.ContainsAny(n, `/\`) || strings.ContainsRune(n, 0) {
		return "", &StopRunError{Message: "文件名无效: " + name}
	}
	return n, nil
}

func localOpErr(msg string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrPathEscapesRoot) || errors.Is(err, ErrCrossDevice) || errors.Is(err, ErrAlreadyExists) {
		return fmt.Errorf("%s: %w", msg, err)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return wrapNotFoundError(msg, err)
	}
	return fmt.Errorf("%s: %w", msg, err)
}

// ResolveDir normalizes a directory reference to a "/relative" ID and verifies it stays inside root.
func (c *LocalClient) ResolveDir(ctx context.Context, ref string) (string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return "", err
	}
	rel, _, err := c.resolve(ref, true)
	if err != nil {
		return "", err
	}
	return rel, nil
}

// ListDir lists the children of dirID.
func (c *LocalClient) ListDir(ctx context.Context, dirID string) ([]Entry, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	rel, abs, err := c.resolve(dirID, true)
	if err != nil {
		return nil, err
	}
	des, err := os.ReadDir(abs)
	if err != nil {
		return nil, localOpErr("列举本地目录失败: "+rel, err)
	}
	out := make([]Entry, 0, len(des))
	for _, de := range des {
		info, ierr := de.Info()
		if ierr != nil {
			continue
		}
		isDir := de.IsDir()
		size := info.Size()
		if de.Type()&fs.ModeSymlink != 0 {
			// Follow links for classification only when the target stays inside root.
			if _, target, rerr := c.resolve(path.Join(rel, de.Name()), true); rerr == nil {
				if st, serr := os.Stat(target); serr == nil {
					isDir = st.IsDir()
					size = st.Size()
				}
			}
		}
		if isDir {
			size = 0
		}
		out = append(out, Entry{
			ID:    joinCD2Path(rel, de.Name()),
			Name:  de.Name(),
			IsDir: isDir,
			Size:  size,
			Mtime: info.ModTime().Unix(),
		})
	}
	return out, nil
}

// Mkdir creates parentID/name (idempotent for existing directories).
func (c *LocalClient) Mkdir(ctx context.Context, parentID, name string, pacer *Pacer) (string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return "", err
	}
	n, err := validLeafName(name)
	if err != nil {
		return "", err
	}
	parentRel, _, err := c.resolve(parentID, true)
	if err != nil {
		return "", err
	}
	if err := pacer.Act(ctx, "创建目录: "+n); err != nil {
		return "", err
	}
	targetRel := joinCD2Path(parentRel, n)
	if pacer != nil && pacer.DryRun {
		return targetRel, nil
	}
	_, abs, err := c.resolve(targetRel, true)
	if err != nil {
		return "", err
	}
	if st, serr := os.Stat(abs); serr == nil {
		if !st.IsDir() {
			return "", &StopRunError{Message: fmt.Sprintf("本地创建目录失败 (%s): 同名路径已存在且不是目录", targetRel)}
		}
		return targetRel, nil
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", localOpErr("本地创建目录失败: "+targetRel, err)
	}
	return targetRel, nil
}

// Rename renames id inside its current directory. An existing sibling with newName is never overwritten.
func (c *LocalClient) Rename(ctx context.Context, id, newName string, pacer *Pacer) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	n, err := validLeafName(newName)
	if err != nil {
		return err
	}
	rel, abs, err := c.resolve(id, false)
	if err != nil {
		return err
	}
	if rel == "/" {
		return &StopRunError{Message: "不能重命名本地根目录"}
	}
	if err := pacer.Act(ctx, "重命名: "+path.Base(rel)+" -> "+n); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	dst := filepath.Join(filepath.Dir(abs), n)
	if _, err := os.Lstat(abs); err != nil {
		return localOpErr("本地重命名失败: "+rel, err)
	}
	if _, err := os.Lstat(dst); err == nil && !strings.EqualFold(dst, abs) {
		return fmt.Errorf("本地重命名失败 (%s -> %s): %w", rel, n, ErrAlreadyExists)
	}
	if err := os.Rename(abs, dst); err != nil {
		return localOpErr("本地重命名失败: "+rel, err)
	}
	return nil
}

// Move moves id into targetDirID keeping its name; falls back to copy+delete across filesystems.
func (c *LocalClient) Move(ctx context.Context, id, targetDirID string, pacer *Pacer) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	srcRel, srcAbs, err := c.resolve(id, false)
	if err != nil {
		return err
	}
	if srcRel == "/" {
		return &StopRunError{Message: "不能移动本地根目录"}
	}
	dstDirRel, dstDirAbs, err := c.resolve(targetDirID, true)
	if err != nil {
		return err
	}
	if err := pacer.Act(ctx, "移动: "+path.Base(srcRel)+" -> "+dstDirRel); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	dst := filepath.Join(dstDirAbs, filepath.Base(srcAbs))
	srcInfo, err := os.Lstat(srcAbs)
	if err != nil {
		return localOpErr("本地移动失败: "+srcRel, err)
	}
	if srcInfo.IsDir() && (dst == srcAbs || isUnderOS(srcAbs, dstDirAbs)) {
		return &StopRunError{Message: "不能将目录移动到其自身或子目录内"}
	}
	if _, err := os.Lstat(dst); err == nil {
		if dst == srcAbs {
			return nil
		}
		return fmt.Errorf("本地移动失败 (%s -> %s): %w", srcRel, dstDirRel, ErrAlreadyExists)
	}
	if err := os.MkdirAll(dstDirAbs, 0o755); err != nil {
		return localOpErr("创建本地目标目录失败: "+dstDirRel, err)
	}
	if err := os.Rename(srcAbs, dst); err != nil {
		if !isCrossDeviceErr(err) {
			return localOpErr("本地移动失败: "+srcRel, err)
		}
		if err := copyTree(srcAbs, dst); err != nil {
			_ = os.RemoveAll(dst)
			return localOpErr("本地跨盘移动(复制)失败: "+srcRel, err)
		}
		if err := os.RemoveAll(srcAbs); err != nil {
			return localOpErr("本地跨盘移动后删除源失败: "+srcRel, err)
		}
	}
	return nil
}

// Delete removes the given IDs (files or directory trees). The root itself can never be deleted.
func (c *LocalClient) Delete(ctx context.Context, ids []string, pacer *Pacer, what string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	targets := make([]string, 0, len(ids))
	rels := make([]string, 0, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			continue
		}
		rel, abs, err := c.resolve(id, false)
		if err != nil {
			return err
		}
		if rel == "/" || filepath.Clean(abs) == filepath.Clean(c.root) || (c.realRoot != "" && filepath.Clean(abs) == filepath.Clean(c.realRoot)) {
			return &StopRunError{Message: "拒绝删除本地根目录"}
		}
		targets = append(targets, abs)
		rels = append(rels, rel)
	}
	if len(targets) == 0 {
		return nil
	}
	label := strings.TrimSpace(what)
	if label == "" {
		label = fmt.Sprintf("删除 %d 项", len(targets))
	}
	if err := pacer.Act(ctx, label); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	for i, abs := range targets {
		if filepath.Clean(abs) == filepath.Clean(c.root) || (c.realRoot != "" && filepath.Clean(abs) == filepath.Clean(c.realRoot)) {
			return &StopRunError{Message: "拒绝删除本地根目录"}
		}
		if _, err := os.Lstat(abs); errors.Is(err, fs.ErrNotExist) {
			return localOpErr("本地删除失败: "+rels[i], err)
		}
		if err := os.RemoveAll(abs); err != nil {
			return localOpErr("本地删除失败: "+rels[i], err)
		}
	}
	return nil
}

// GetDownloadSource returns the absolute local path of a file for ffmpeg/ffprobe.
func (c *LocalClient) GetDownloadSource(ctx context.Context, fileID string, _ DownloadOptions) (*DownloadSource, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	rel, abs, err := c.resolve(fileID, true)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return nil, localOpErr("本地文件不存在: "+rel, err)
	}
	if st.IsDir() {
		return nil, fmt.Errorf("目标路径是目录，无法作为文件读取: %s", rel)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		real = abs
	}
	return &DownloadSource{LocalPath: real}, nil
}

// DownloadBytes reads a file up to maxBytes.
func (c *LocalClient) DownloadBytes(ctx context.Context, fileID string, maxBytes int64, _ DownloadOptions) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	src, err := c.GetDownloadSource(ctx, fileID, DownloadOptions{})
	if err != nil {
		return nil, err
	}
	f, err := os.Open(src.LocalPath)
	if err != nil {
		return nil, localOpErr("读取本地文件失败: "+fileID, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file size exceeds limit %d bytes", maxBytes)
	}
	return data, nil
}

// UploadFile writes data to parentDirID/fileName with create-only semantics (like 115): an existing file is kept and
// ErrAlreadyExists returned. Use ReplaceFile for policy-based overwriting. The write is atomic (temp file + rename).
func (c *LocalClient) UploadFile(ctx context.Context, parentDirID, fileName string, data []byte, pacer *Pacer) (string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return "", err
	}
	n, err := validLeafName(fileName)
	if err != nil {
		return "", err
	}
	parentRel, parentAbs, err := c.resolve(parentDirID, true)
	if err != nil {
		return "", err
	}
	if err := pacer.Act(ctx, "写入文件: "+n); err != nil {
		return "", err
	}
	targetRel := joinCD2Path(parentRel, n)
	if pacer != nil && pacer.DryRun {
		return targetRel, nil
	}
	if err := os.MkdirAll(parentAbs, 0o755); err != nil {
		return "", localOpErr("创建本地目录失败: "+parentRel, err)
	}
	dst := filepath.Join(parentAbs, n)
	if _, err := os.Lstat(dst); err == nil {
		return "", fmt.Errorf("本地目标已存在同名项目 %s，已保留原件: %w", n, ErrAlreadyExists)
	}
	if err := writeFileAtomic(dst, data, false); err != nil {
		return "", localOpErr("写入本地文件失败: "+targetRel, err)
	}
	return targetRel, nil
}

// ReplaceFile applies an OverwritePolicy atomically on the local filesystem: new content is written to a temp file,
// the previous file is renamed to ".kk_bak_<ts>_<name>", the temp file renamed into place and the backup removed;
// failures restore the original.
func (c *LocalClient) ReplaceFile(ctx context.Context, parentDirID, fileName string, data []byte, policy OverwritePolicy, pacer *Pacer) (ReplaceResult, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return ReplaceResult{}, err
	}
	n, err := validLeafName(fileName)
	if err != nil {
		return ReplaceResult{}, err
	}
	policy = NormalizeOverwritePolicy(string(policy))
	parentRel, parentAbs, err := c.resolve(parentDirID, true)
	if err != nil {
		return ReplaceResult{}, err
	}
	targetRel := joinCD2Path(parentRel, n)
	dst := filepath.Join(parentAbs, n)
	if pacer != nil && pacer.DryRun {
		if err := pacer.Act(ctx, "写入文件: "+n); err != nil {
			return ReplaceResult{}, err
		}
		return ReplaceResult{ID: targetRel, Action: ReplaceActionDryRun}, nil
	}

	st, statErr := os.Lstat(dst)
	exists := statErr == nil
	if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return ReplaceResult{}, localOpErr("检查本地目标失败: "+targetRel, statErr)
	}
	if exists && st.IsDir() {
		return ReplaceResult{}, fmt.Errorf("目标位置已存在同名目录 %s: %w", n, ErrAlreadyExists)
	}
	if exists {
		switch policy {
		case OverwriteFillMissing:
			return ReplaceResult{ID: targetRel, Action: ReplaceActionSkipped}, nil
		case OverwriteOverwrite:
		default:
			return ReplaceResult{}, fmt.Errorf("本地目标已存在 %s，已保留原件: %w", n, ErrAlreadyExists)
		}
	}
	if err := pacer.Act(ctx, "写入文件: "+n); err != nil {
		return ReplaceResult{}, err
	}
	if err := os.MkdirAll(parentAbs, 0o755); err != nil {
		return ReplaceResult{}, localOpErr("创建本地目录失败: "+parentRel, err)
	}
	if !exists {
		if err := writeFileAtomic(dst, data, false); err != nil {
			return ReplaceResult{}, localOpErr("写入本地文件失败: "+targetRel, err)
		}
		return ReplaceResult{ID: targetRel, Action: ReplaceActionCreated}, nil
	}

	// overwrite existing: write temp, swap with backup.
	tmp, err := writeTempBeside(dst, data)
	if err != nil {
		return ReplaceResult{}, localOpErr("写入本地临时文件失败: "+targetRel, err)
	}
	bak := filepath.Join(parentAbs, backupName(n, replaceNow()))
	if err := os.Rename(dst, bak); err != nil {
		_ = os.Remove(tmp)
		return ReplaceResult{}, localOpErr("备份本地原文件失败: "+targetRel, err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		if rerr := os.Rename(bak, dst); rerr != nil {
			return ReplaceResult{}, &StopRunError{Message: fmt.Sprintf("覆盖 %s 失败且无法恢复备份 %s", targetRel, filepath.Base(bak)), Err: errors.Join(err, rerr)}
		}
		return ReplaceResult{}, localOpErr("覆盖本地文件失败，已恢复原文件: "+targetRel, err)
	}
	res := ReplaceResult{ID: targetRel, Action: ReplaceActionReplaced}
	if err := os.Remove(bak); err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("新文件已写入，但删除备份 %s 失败: %v", filepath.Base(bak), err))
	}
	return res, nil
}

// CopyFile copies a regular file into targetDirID (as newName, or the source name when empty).
func (c *LocalClient) CopyFile(ctx context.Context, srcID, targetDirID, newName string, pacer *Pacer) (string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return "", err
	}
	srcRel, srcAbs, dstRel, dstAbs, err := c.prepareTransfer(srcID, targetDirID, newName)
	if err != nil {
		return "", err
	}
	if err := pacer.Act(ctx, "复制: "+path.Base(srcRel)+" -> "+path.Dir(dstRel)); err != nil {
		return "", err
	}
	if pacer != nil && pacer.DryRun {
		return dstRel, nil
	}
	if err := os.MkdirAll(filepath.Dir(dstAbs), 0o755); err != nil {
		return "", localOpErr("创建本地目录失败", err)
	}
	if err := copyFileExclusive(ctx, srcAbs, dstAbs); err != nil {
		return "", localOpErr("本地复制失败: "+srcRel, err)
	}
	return dstRel, nil
}

// LinkFile creates a hardlink or symlink to srcID inside targetDirID. Hardlinks across filesystems return
// ErrCrossDevice. Symlinks point at the absolute source path.
func (c *LocalClient) LinkFile(ctx context.Context, srcID, targetDirID, newName string, mode LinkMode, pacer *Pacer) (string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return "", err
	}
	srcRel, srcAbs, dstRel, dstAbs, err := c.prepareTransfer(srcID, targetDirID, newName)
	if err != nil {
		return "", err
	}
	if mode == "" {
		mode = LinkHard
	}
	if mode != LinkHard && mode != LinkSoft {
		return "", &StopRunError{Message: "不支持的链接模式: " + string(mode)}
	}
	if err := pacer.Act(ctx, fmt.Sprintf("%s: %s -> %s", mode, path.Base(srcRel), path.Dir(dstRel))); err != nil {
		return "", err
	}
	if pacer != nil && pacer.DryRun {
		return dstRel, nil
	}
	if err := os.MkdirAll(filepath.Dir(dstAbs), 0o755); err != nil {
		return "", localOpErr("创建本地目录失败", err)
	}
	switch mode {
	case LinkHard:
		if !sameVolume(srcAbs, filepath.Dir(dstAbs)) {
			return "", fmt.Errorf("%w: %s", ErrCrossDevice, srcRel)
		}
		if err := os.Link(srcAbs, dstAbs); err != nil {
			if isCrossDeviceErr(err) {
				return "", fmt.Errorf("%w: %s", ErrCrossDevice, srcRel)
			}
			if errors.Is(err, fs.ErrExist) {
				return "", fmt.Errorf("本地硬链接目标已存在 %s: %w", dstRel, ErrAlreadyExists)
			}
			return "", localOpErr("创建硬链接失败: "+srcRel, err)
		}
	case LinkSoft:
		real, rerr := filepath.EvalSymlinks(srcAbs)
		if rerr != nil {
			real = srcAbs
		}
		if err := os.Symlink(real, dstAbs); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return "", fmt.Errorf("本地符号链接目标已存在 %s: %w", dstRel, ErrAlreadyExists)
			}
			return "", localOpErr("创建符号链接失败: "+srcRel, err)
		}
	}
	return dstRel, nil
}

// prepareTransfer resolves and validates a file copy/link request.
func (c *LocalClient) prepareTransfer(srcID, targetDirID, newName string) (srcRel, srcAbs, dstRel, dstAbs string, err error) {
	srcRel, srcAbs, err = c.resolve(srcID, true)
	if err != nil {
		return
	}
	st, serr := os.Stat(srcAbs)
	if serr != nil {
		err = localOpErr("本地源文件不存在: "+srcRel, serr)
		return
	}
	if st.IsDir() {
		err = &StopRunError{Message: "仅支持复制/链接文件，源是目录: " + srcRel}
		return
	}
	var dirRel string
	dirRel, _, err = c.resolve(targetDirID, true)
	if err != nil {
		return
	}
	name := strings.TrimSpace(newName)
	if name == "" {
		name = filepath.Base(srcAbs)
	}
	name, err = validLeafName(name)
	if err != nil {
		return
	}
	dstRel = joinCD2Path(dirRel, name)
	dstAbs = filepath.Join(c.root, filepath.FromSlash(strings.TrimPrefix(dstRel, "/")))
	if _, serr := os.Lstat(dstAbs); serr == nil {
		err = fmt.Errorf("本地目标已存在 %s: %w", dstRel, ErrAlreadyExists)
		return
	}
	// The (possibly not yet created) target dir must not escape through a symlink either.
	if err = c.ensureInsideReal(filepath.Dir(dstAbs)); err != nil {
		return
	}
	return
}

// --- helpers ---

func writeTempBeside(dst string, data []byte) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(dst), ".kk_tmp_*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	_ = os.Chmod(name, 0o644)
	return name, nil
}

// writeFileAtomic writes via temp file + rename; replace=false refuses to clobber a file created concurrently.
func writeFileAtomic(dst string, data []byte, replace bool) error {
	tmp, err := writeTempBeside(dst, data)
	if err != nil {
		return err
	}
	if !replace {
		if _, err := os.Lstat(dst); err == nil {
			_ = os.Remove(tmp)
			return ErrAlreadyExists
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func copyFileExclusive(ctx context.Context, src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, cerr := io.Copy(out, &ctxReader{ctx: ctx, r: in})
	if cerr == nil {
		cerr = out.Sync()
	}
	if clerr := out.Close(); cerr == nil {
		cerr = clerr
	}
	if cerr != nil {
		_ = os.Remove(dst)
	}
	return cerr
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func copyTree(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	switch {
	case info.IsDir():
		if err := os.MkdirAll(dst, info.Mode().Perm()|0o700); err != nil {
			return err
		}
		des, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, de := range des {
			if err := copyTree(filepath.Join(src, de.Name()), filepath.Join(dst, de.Name())); err != nil {
				return err
			}
		}
		return nil
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	default:
		return copyFileExclusive(context.Background(), src, dst)
	}
}

// sameVolume is a cheap pre-check for hardlinks: on Windows hardlinks cannot span drive letters.
func sameVolume(a, b string) bool {
	if runtime.GOOS != "windows" {
		return true // os.Link reports EXDEV for the real answer
	}
	return strings.EqualFold(filepath.VolumeName(a), filepath.VolumeName(b))
}

func isCrossDeviceErr(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		// EXDEV (18) on unix, ERROR_NOT_SAME_DEVICE (17) on Windows.
		if (runtime.GOOS == "windows" && errno == 17) || (runtime.GOOS != "windows" && errno == 18) {
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "cross-device") ||
		strings.Contains(msg, "invalid cross") ||
		strings.Contains(msg, "not the same device") ||
		strings.Contains(msg, "different disk drive")
}
