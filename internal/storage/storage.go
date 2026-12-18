package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	eerrors "github.com/deadblue/elevengo/lowlevel/errors"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// DefaultMaxCollectDepth is the default maximum subdirectory depth when collecting a resource.
const DefaultMaxCollectDepth = 6

// Entry describes a file or directory on a remote cloud storage backend.
type Entry struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	IsDir    bool   `json:"is_dir"`
	Size     int64  `json:"size"`
	Mtime    int64  `json:"mtime"`
	PickCode string `json:"pick_code,omitempty"`
	Sha1     string `json:"sha1,omitempty"`
}

// Client abstracts remote file operations across CloudDrive2 and 115 backends.
type Client interface {
	BackendName() string
	TestConnection(ctx context.Context) error
	ResolveDir(ctx context.Context, ref string) (string, error)
	ListDir(ctx context.Context, dirID string) ([]Entry, error)
	Mkdir(ctx context.Context, parentID, name string, pacer *Pacer) (string, error)
	Rename(ctx context.Context, id, newName string, pacer *Pacer) error
	Move(ctx context.Context, id, targetDirID string, pacer *Pacer) error
	Delete(ctx context.Context, ids []string, pacer *Pacer, what string) error
}

// FileMovePathClient is an optional capability for backends whose Move reports the actual destination
// path/ID (e.g. CloudDrive2 ResultFilePaths on server-side conflict rename).
type FileMovePathClient interface {
	MoveWithResult(ctx context.Context, id, targetDirID string, pacer *Pacer) (string, error)
}

// DownloadOptions configures how remote download URLs or local FUSE paths are resolved.
type DownloadOptions struct {
	Cd2HttpBaseURL   string
	LocalMountPrefix string
}

// DownloadSource represents a local path or authenticated HTTP source readable by ffmpeg or HTTP downloaders.
type DownloadSource struct {
	URL       string
	LocalPath string
	Headers   map[string]string
	Duration  float64
}

// FileAccessClient is an optional storage capability for reading bundled images or resolving video stream URLs.
type FileAccessClient interface {
	GetDownloadSource(ctx context.Context, fileID string, opts DownloadOptions) (*DownloadSource, error)
	DownloadBytes(ctx context.Context, fileID string, maxBytes int64, opts DownloadOptions) ([]byte, error)
}

// DirectURLRequest describes a request to resolve a short-lived HTTP 302 direct URL.
type DirectURLRequest struct {
	FileID    string
	PickCode  string
	FilePath  string
	UserAgent string
	Options   DownloadOptions
}

// DirectURLResult holds a resolved direct URL, optional headers, cache metadata, and expiration.
type DirectURLResult struct {
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	ExpiresAt int64             `json:"expires_at,omitempty"`
	Cached    bool              `json:"cached,omitempty"`
	PickCode  string            `json:"pick_code,omitempty"`
}

// DirectURLResolver is an optional storage capability for resolving cached HTTP 302 direct URLs.
type DirectURLResolver interface {
	ResolveDirectURL(ctx context.Context, req DirectURLRequest) (*DirectURLResult, error)
}

// FileUploadClient is an optional storage capability for uploading small cover files back to cloud storage.
type FileUploadClient interface {
	UploadFile(ctx context.Context, parentDirID, fileName string, data []byte, pacer *Pacer) (string, error)
}

// OverwritePolicy controls how generated artifacts (poster/NFO/subtitles...) treat an already existing target file.
type OverwritePolicy string

const (
	// OverwriteFailIfExists refuses to touch an existing file and reports ErrAlreadyExists.
	OverwriteFailIfExists OverwritePolicy = "fail_if_exists"
	// OverwriteFillMissing keeps an existing file untouched and only creates missing ones.
	OverwriteFillMissing OverwritePolicy = "fill_missing"
	// OverwriteOverwrite replaces an existing file safely (backup first, restore on failure).
	OverwriteOverwrite OverwritePolicy = "overwrite"
)

// NormalizeOverwritePolicy maps free-form/legacy values to a known policy (default fail_if_exists).
func NormalizeOverwritePolicy(raw string) OverwritePolicy {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(OverwriteFillMissing), "fill", "skip", "skip_existing":
		return OverwriteFillMissing
	case string(OverwriteOverwrite), "replace", "force":
		return OverwriteOverwrite
	default:
		return OverwriteFailIfExists
	}
}

// ErrAlreadyExists is returned (wrapped) when a target already exists and the policy forbids replacing it.
var ErrAlreadyExists = errors.New("target already exists")

// Replace actions reported in ReplaceResult.Action.
const (
	ReplaceActionCreated  = "created"
	ReplaceActionSkipped  = "skipped_existing"
	ReplaceActionReplaced = "replaced"
	ReplaceActionDryRun   = "dry_run"
)

// ReplaceResult describes the outcome of FileReplaceClient.ReplaceFile.
type ReplaceResult struct {
	// ID is the ID of the file that exists at the destination afterwards (new upload or untouched existing file).
	ID string `json:"id"`
	// Action is one of the ReplaceAction* constants.
	Action string `json:"action"`
	// Warnings holds non-fatal problems (e.g. the backup could not be deleted after a successful replace).
	Warnings []string `json:"warnings,omitempty"`
}

// FileCopyClient is an optional storage capability for copying a single file into another directory.
// newName may be empty to keep the source name. Existing targets are never overwritten.
type FileCopyClient interface {
	CopyFile(ctx context.Context, srcID, targetDirID, newName string, pacer *Pacer) (string, error)
}

// LinkMode selects hardlink or symlink creation in FileLinkClient.LinkFile.
type LinkMode string

const (
	LinkHard LinkMode = "hardlink"
	LinkSoft LinkMode = "symlink"
)

// FileLinkClient is an optional storage capability for linking a file into another directory without copying data.
// Hardlinks fail with ErrCrossDevice when source and target are on different filesystems.
type FileLinkClient interface {
	LinkFile(ctx context.Context, srcID, targetDirID, newName string, mode LinkMode, pacer *Pacer) (string, error)
}

// FileReplaceClient is an optional storage capability for policy-driven, rollback-safe file replacement.
type FileReplaceClient interface {
	ReplaceFile(ctx context.Context, parentDirID, fileName string, data []byte, policy OverwritePolicy, pacer *Pacer) (ReplaceResult, error)
}

// SafeDeleteClient is an optional storage capability for non-recursive, type-checked deletion.
// DeleteFile removes exactly one non-directory entry; DeleteEmptyDir removes a directory only when it
// is empty at the moment of removal (atomic, never recursive), so concurrent writes are never lost.
type SafeDeleteClient interface {
	DeleteFile(ctx context.Context, id string, pacer *Pacer, what string) error
	DeleteEmptyDir(ctx context.Context, id string, pacer *Pacer, what string) error
}

// InstanceIDProvider is optionally implemented by storage clients that can report a stable identity
// for the storage namespace they operate on (e.g. "local:/abs/real/root").
type InstanceIDProvider interface {
	StorageInstanceID() string
}

// ErrNotDirectory / ErrIsDirectory / ErrDirNotEmpty are returned (wrapped) by SafeDeleteClient implementations.
var (
	ErrNotDirectory = errors.New("目标不是目录")
	ErrIsDirectory  = errors.New("目标是目录")
	ErrDirNotEmpty  = errors.New("目录非空")
)

// ErrContentHashUnsupported is returned by ComputeFileSHA256 when the backend cannot provide file content.
var ErrContentHashUnsupported = errors.New("存储后端不支持读取文件内容以计算哈希")

// ContentHashPrefix is the prefix of full-file content fingerprints produced by ComputeFileSHA256.
const ContentHashPrefix = "sha256:"

// IsContentHash reports whether fp is a full-content fingerprint ("sha256:<64 hex>").
func IsContentHash(fp string) bool {
	fp = strings.TrimSpace(fp)
	return strings.HasPrefix(fp, ContentHashPrefix) && len(fp) == len(ContentHashPrefix)+64
}

// ComputeFileSHA256 returns the full-file content hash ("sha256:<hex>") of fileID. Local paths (OSPathResolver)
// are hashed via os.Open; otherwise FileAccessClient download sources are streamed. Directories are rejected.
func ComputeFileSHA256(ctx context.Context, client Client, fileID string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if client == nil {
		return "", &StopRunError{Message: "storage client is nil"}
	}
	if strings.TrimSpace(fileID) == "" {
		return "", errors.New("文件 ID 为空")
	}
	if r, ok := client.(OSPathResolver); ok {
		if p, ok := r.ResolveOSPath(fileID); ok {
			return hashLocalFile(ctx, p)
		}
	}
	fa, ok := client.(FileAccessClient)
	if !ok {
		return "", ErrContentHashUnsupported
	}
	src, err := fa.GetDownloadSource(ctx, fileID, DownloadOptions{})
	if err != nil {
		return "", err
	}
	if src == nil {
		return "", ErrContentHashUnsupported
	}
	if strings.TrimSpace(src.LocalPath) != "" {
		return hashLocalFile(ctx, src.LocalPath)
	}
	if strings.TrimSpace(src.URL) == "" {
		return "", ErrContentHashUnsupported
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		return "", err
	}
	for k, v := range src.Headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	h := sha256.New()
	if _, err := io.Copy(h, &ctxReader{ctx: ctx, r: resp.Body}); err != nil {
		return "", err
	}
	return ContentHashPrefix + hex.EncodeToString(h.Sum(nil)), nil
}

func hashLocalFile(ctx context.Context, p string) (string, error) {
	st, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		return "", fmt.Errorf("%w: %s", ErrIsDirectory, p)
	}
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, &ctxReader{ctx: ctx, r: f}); err != nil {
		return "", err
	}
	return ContentHashPrefix + hex.EncodeToString(h.Sum(nil)), nil
}

// StopRunError signals a fatal storage/rate-limit/cancellation error that must abort the current run.
type StopRunError struct {
	Message string
	Err     error
}

// Error implements the error interface.
func (e *StopRunError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" && e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.Err)
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return "run stopped"
}

// Unwrap exposes the underlying error cause if present.
func (e *StopRunError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func wrapStopRun(msg string, err error) error {
	if err == nil {
		return nil
	}
	var stopErr *StopRunError
	if errors.As(err, &stopErr) {
		return err
	}
	return &StopRunError{Message: msg, Err: err}
}

func isCloudNotFoundMessage(msg string) bool {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, excluded := range []string{
		"unimplemented",
		"not implemented",
		"method not found",
		"service not found",
		"unknown service",
		"unknown method",
	} {
		if strings.Contains(lower, excluded) {
			return false
		}
	}
	if strings.Contains(lower, "not found") ||
		strings.Contains(lower, "not exist") ||
		strings.Contains(lower, "doesn't exist") ||
		strings.Contains(lower, "don't exist") ||
		strings.Contains(lower, "no such") ||
		strings.Contains(lower, "enoent") {
		return true
	}
	return strings.Contains(trimmed, "不存在") ||
		strings.Contains(trimmed, "未找到") ||
		strings.Contains(trimmed, "找不到")
}

// IsNotFoundError reports whether err represents a genuine missing file or directory
// on local or remote storage backends (excluding network/timeout/permission errors).
func IsNotFoundError(err error) bool {
	return isCloudNotFoundError(err)
}

func isCloudNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, eerrors.ErrNotExist) {
		return true
	}
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.NotFound:
			return true
		case codes.Unauthenticated,
			codes.PermissionDenied,
			codes.Unavailable,
			codes.Canceled,
			codes.DeadlineExceeded,
			codes.ResourceExhausted,
			codes.Unimplemented:
			return false
		default:
			return isCloudNotFoundMessage(st.Message())
		}
	}
	return isCloudNotFoundMessage(err.Error())
}

func wrapNotFoundError(msg string, err error) error {
	if err == nil {
		if strings.Contains(strings.ToLower(msg), "not found") {
			return errors.New(msg)
		}
		return fmt.Errorf("%s (not found)", msg)
	}
	if strings.Contains(strings.ToLower(err.Error()), "not found") || strings.Contains(strings.ToLower(msg), "not found") {
		return fmt.Errorf("%s: %w", msg, err)
	}
	return fmt.Errorf("%s (not found): %w", msg, err)
}

func wrapCloudOpError(msg string, err error) error {
	if err == nil {
		return nil
	}
	var stopErr *StopRunError
	if errors.As(err, &stopErr) {
		return err
	}
	if isCloudNotFoundError(err) {
		return wrapNotFoundError(msg, err)
	}
	return wrapStopRun(msg, err)
}

// Pacer enforces per-run operation caps, random cooldown delays, and cancellation checks.
type Pacer struct {
	DelayMin time.Duration
	DelayMax time.Duration
	MaxOps   int
	DryRun   bool
	OnOp     func(ops, maxOps int, what string, sleeping bool)

	mu  sync.Mutex
	ops int
}

// NewPacer constructs a Pacer with explicit delay, cap, dry-run flag, and callback.
func NewPacer(delayMin, delayMax time.Duration, maxOps int, dryRun bool, onOp func(ops, maxOps int, what string, sleeping bool)) *Pacer {
	return &Pacer{
		DelayMin: delayMin,
		DelayMax: delayMax,
		MaxOps:   maxOps,
		DryRun:   dryRun,
		OnOp:     onOp,
	}
}

// NewPacerFromConfig creates a Pacer configured from EngineConfig.
func NewPacerFromConfig(cfg config.EngineConfig, dryRun bool, onOp func(ops, maxOps int, what string, sleeping bool)) *Pacer {
	return &Pacer{
		DelayMin: time.Duration(cfg.OpDelayMinSec) * time.Second,
		DelayMax: time.Duration(cfg.OpDelayMaxSec) * time.Second,
		MaxOps:   cfg.MaxOpsPerRun,
		DryRun:   dryRun,
		OnOp:     onOp,
	}
}

// Ops returns the number of operations recorded so far.
func (p *Pacer) Ops() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ops
}

// Act checks cancellation and op limits, emits OnOp, and sleeps in [DelayMin, DelayMax] when not dry-run.
func (p *Pacer) Act(ctx context.Context, what string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return &StopRunError{Message: "任务已取消", Err: err}
	}
	if p == nil {
		return nil
	}

	p.mu.Lock()
	if p.MaxOps > 0 && p.ops >= p.MaxOps {
		maxOps := p.MaxOps
		p.mu.Unlock()
		return &StopRunError{
			Message: fmt.Sprintf("操作次数已达上限 (%d/%d): %s", maxOps, maxOps, what),
		}
	}
	p.ops++
	ops := p.ops
	maxOps := p.MaxOps
	dryRun := p.DryRun
	delayMin := p.DelayMin
	delayMax := p.DelayMax
	onOp := p.OnOp
	p.mu.Unlock()

	var delay time.Duration
	if !dryRun {
		if delayMin < 0 {
			delayMin = 0
		}
		if delayMax < delayMin {
			delayMax = delayMin
		}
		if delayMax > delayMin {
			span := int64(delayMax - delayMin)
			delay = delayMin + time.Duration(rand.Int64N(span+1))
		} else {
			delay = delayMin
		}
	}

	sleeping := !dryRun && delay > 0
	if onOp != nil {
		onOp(ops, maxOps, what, sleeping)
	}

	if sleeping {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return &StopRunError{Message: "限速等待被取消", Err: ctx.Err()}
		case <-timer.C:
		}
	}
	return nil
}

// CollectResource recursively collects all file entries under entry up to maxDepth subdirectories.
// When maxDepth <= 0, DefaultMaxCollectDepth (6) is used.
func CollectResource(ctx context.Context, c Client, entry Entry, maxDepth int) ([]Entry, error) {
	return CollectResourceExcluding(ctx, c, entry, maxDepth, nil)
}

// CollectResourceExcluding recursively collects all file entries under entry up to maxDepth subdirectories,
// skipping any directory whose normalized path/ID is in excludedDirs.
// When maxDepth <= 0, DefaultMaxCollectDepth (6) is used.
func CollectResourceExcluding(ctx context.Context, c Client, entry Entry, maxDepth int, excludedDirs map[string]struct{}) ([]Entry, error) {
	files, _, err := CollectResourceExcludingWithParents(ctx, c, entry, maxDepth, excludedDirs)
	return files, err
}

// CollectResourceExcludingWithParents behaves like CollectResourceExcluding and also returns a map from
// each collected file ID to its direct parent directory ID.
func CollectResourceExcludingWithParents(ctx context.Context, c Client, entry Entry, maxDepth int, excludedDirs map[string]struct{}) ([]Entry, map[string]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, &StopRunError{Message: "收集资源已取消", Err: err}
	}
	if maxDepth <= 0 {
		maxDepth = DefaultMaxCollectDepth
	}
	if !entry.IsDir {
		return []Entry{entry}, nil, nil
	}
	if c == nil {
		return nil, nil, &StopRunError{Message: "storage client is nil"}
	}

	// CD2 and the local backend both use slash-separated path IDs.
	isCD2 := strings.EqualFold(c.BackendName(), config.BackendCD2) || strings.EqualFold(c.BackendName(), backendLocalName)
	var normExcluded map[string]struct{}
	if len(excludedDirs) > 0 {
		normExcluded = make(map[string]struct{}, len(excludedDirs))
		for raw := range excludedDirs {
			if norm := normalizeExcludeDirID(raw, isCD2); norm != "" {
				normExcluded[norm] = struct{}{}
			}
		}
	}
	isExcluded := func(id string) bool {
		if len(normExcluded) == 0 {
			return false
		}
		norm := normalizeExcludeDirID(id, isCD2)
		if norm == "" {
			return false
		}
		_, skip := normExcluded[norm]
		return skip
	}
	if isExcluded(entry.ID) {
		return nil, nil, nil
	}

	var files []Entry
	parents := make(map[string]string)
	var walk func(dirID string, depth int) error
	walk = func(dirID string, depth int) error {
		if err := ctx.Err(); err != nil {
			return &StopRunError{Message: "收集资源已取消", Err: err}
		}
		if depth > maxDepth {
			return fmt.Errorf("目录嵌套超过最大深度 %d: %s", maxDepth, entry.Name)
		}
		children, err := c.ListDir(ctx, dirID)
		if err != nil {
			return wrapCloudOpError("列举目录失败: "+dirID, err)
		}
		for _, child := range children {
			if child.IsDir {
				if isExcluded(child.ID) {
					continue
				}
				if err := walk(child.ID, depth+1); err != nil {
					return err
				}
				continue
			}
			files = append(files, child)
			parents[child.ID] = dirID
		}
		return nil
	}

	if err := walk(entry.ID, 0); err != nil {
		return nil, nil, err
	}
	return files, parents, nil
}

func normalizeExcludeDirID(id string, isCD2 bool) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return ""
	}
	if !isCD2 {
		return trimmed
	}
	s := strings.ReplaceAll(trimmed, `\`, "/")
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	cleaned := path.Clean(s)
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

// EnsureDir resolves or creates a nested relative path under parentID.
func EnsureDir(ctx context.Context, c Client, parentID, relPath string, pacer *Pacer) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c == nil {
		return "", &StopRunError{Message: "storage client is nil"}
	}
	cleaned := path.Clean(strings.ReplaceAll(strings.TrimSpace(relPath), `\`, "/"))
	cleaned = strings.Trim(cleaned, "/")
	if cleaned == "" || cleaned == "." {
		return parentID, nil
	}

	curID := parentID
	dryCreated := false
	for _, seg := range strings.Split(cleaned, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		if !dryCreated {
			entries, err := c.ListDir(ctx, curID)
			if err != nil {
				return "", wrapStopRun("检查目标目录失败: "+seg, err)
			}
			foundID := ""
			for _, e := range entries {
				if e.IsDir && e.Name == seg {
					foundID = e.ID
					break
				}
			}
			if foundID != "" {
				curID = foundID
				continue
			}
		}
		nextID, err := c.Mkdir(ctx, curID, seg, pacer)
		if err != nil {
			return "", err
		}
		curID = nextID
		if pacer != nil && pacer.DryRun {
			dryCreated = true
		}
	}
	return curID, nil
}

// NewClientFactory scopes one active 115 session to an engine. A credential
// change always creates a separate cookie jar. A shared gate also covers
// concurrent requests that are still finishing on the previous session.
func NewClientFactory() func(config.AppConfig) (Client, error) {
	var mu sync.Mutex
	var current *P115Client
	gate := newP115Gate()
	return func(cfg config.AppConfig) (Client, error) {
		if !strings.EqualFold(strings.TrimSpace(cfg.Backend), config.Backend115) {
			return NewClientFromConfig(cfg)
		}
		cred, err := Parse115Cookie(cfg.Cookies115)
		if err != nil {
			return nil, err
		}
		mu.Lock()
		defer mu.Unlock()
		if current == nil || *current.cred != *cred {
			current = newP115Client(cred, gate)
		}
		return current, nil
	}
}

// NewClientFromConfig constructs the configured storage Client implementation.
func NewClientFromConfig(cfg config.AppConfig) (Client, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Backend)) {
	case config.Backend115:
		return NewP115Client(cfg.Cookies115)
	case config.BackendLocal:
		return NewLocalClient(cfg.LocalRoot)
	case config.BackendCD2, "":
		return NewCd2Client(cfg.Cd2Address, cfg.Cd2Token)
	default:
		return nil, &StopRunError{Message: fmt.Sprintf("不支持的存储后端: %s", cfg.Backend)}
	}
}

func fetchBytesWithHeaders(ctx context.Context, rawURL string, headers map[string]string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file size exceeds limit %d bytes", maxBytes)
	}
	return data, nil
}
