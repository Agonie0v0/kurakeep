package strm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/storage"
)

const (
	ActionCreated   = "created"
	ActionUpdated   = "updated"
	ActionUnchanged = "unchanged"
	ActionSkipped   = "skipped"

	defaultMaxSubtitleMB = 10
	maxAllowedSubtitleMB = 100
)

var subtitleExts = map[string]struct{}{
	".srt": {},
	".ass": {},
	".ssa": {},
	".vtt": {},
	".sub": {},
	".idx": {},
	".sup": {},
}

// ArtifactCallback is invoked after a new local file is created on disk.
type ArtifactCallback func(root, targetPath string, data []byte)

// WriteResult describes the outcome of writing a single .strm file.
type WriteResult struct {
	Path   string `json:"path"`
	Action string `json:"action"`
	Bytes  int64  `json:"bytes"`
}

// SubtitleResult describes the outcome of syncing a local subtitle sidecar file.
type SubtitleResult struct {
	Path   string `json:"path"`
	Action string `json:"action"`
	Bytes  int64  `json:"bytes"`
	Reason string `json:"reason,omitempty"`
}

// IsSubtitle reports whether name has a supported subtitle file extension (case-insensitive).
func IsSubtitle(name string) bool {
	trimmed := strings.TrimSpace(name)
	idx := strings.LastIndex(trimmed, ".")
	if idx <= 0 {
		return false
	}
	_, ok := subtitleExts[strings.ToLower(trimmed[idx:])]
	return ok
}

// WriteStrmFile idempotently writes content to targetPath under outputRoot using atomic temp-file replacement.
// If the existing file already has identical bytes, it returns ActionUnchanged without modifying disk or mtime.
func WriteStrmFile(
	ctx context.Context,
	outputRoot, targetPath, content string,
	remoteMtime int64,
	dryRun bool,
	onArtifact ArtifactCallback,
) (WriteResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return WriteResult{}, ctx.Err()
	}

	absRoot, absTarget, err := resolvePathUnderRoot(outputRoot, targetPath)
	if err != nil {
		return WriteResult{}, err
	}

	unlock := lockTargetPath(absTarget)
	defer unlock()

	data := []byte(content)
	if st, statErr := os.Lstat(absTarget); statErr == nil {
		if st.IsDir() {
			return WriteResult{}, fmt.Errorf("目标 STRM 路径是目录: %s", absTarget)
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return WriteResult{}, fmt.Errorf("拒绝覆盖符号链接 STRM 文件: %s", absTarget)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return WriteResult{}, statErr
	}

	action := ActionCreated
	if existing, readErr := os.ReadFile(absTarget); readErr == nil {
		if bytes.Equal(existing, data) {
			return WriteResult{
				Path:   absTarget,
				Action: ActionUnchanged,
				Bytes:  int64(len(data)),
			}, nil
		}
		action = ActionUpdated
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return WriteResult{}, readErr
	}

	if dryRun {
		return WriteResult{
			Path:   absTarget,
			Action: action,
			Bytes:  int64(len(data)),
		}, nil
	}

	parentDir := filepath.Dir(absTarget)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return WriteResult{}, fmt.Errorf("创建 STRM 目录失败: %w", err)
	}
	if err := ensurePathNotEscapingBySymlink(absRoot, absTarget); err != nil {
		return WriteResult{}, err
	}

	if err := atomicWriteFile(absTarget, data, remoteMtime); err != nil {
		return WriteResult{}, err
	}

	if action == ActionCreated && onArtifact != nil {
		copied := make([]byte, len(data))
		copy(copied, data)
		onArtifact(absRoot, absTarget, copied)
	}

	return WriteResult{
		Path:   absTarget,
		Action: action,
		Bytes:  int64(len(data)),
	}, nil
}

// SyncSubtitleLocal mirrors a remote subtitle file into localDir under outputRoot when needed.
func SyncSubtitleLocal(
	ctx context.Context,
	outputRoot, localDir, fileName, fileID, backend string,
	size int64,
	maxSubtitleMB int,
	acc storage.FileAccessClient,
	dlOpts storage.DownloadOptions,
	dryRun bool,
	onArtifact ArtifactCallback,
) (SubtitleResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return SubtitleResult{}, ctx.Err()
	}

	_ = backend
	cleanName := strings.TrimSpace(fileName)
	if !isSafeSingleFileName(cleanName) || !IsSubtitle(cleanName) {
		return SubtitleResult{
			Action: ActionSkipped,
			Reason: "非支持的字幕文件",
		}, nil
	}

	limitMB := maxSubtitleMB
	if limitMB <= 0 {
		limitMB = defaultMaxSubtitleMB
	} else if limitMB > maxAllowedSubtitleMB {
		limitMB = maxAllowedSubtitleMB
	}
	maxBytes := int64(limitMB) << 20
	if size > 0 && size > maxBytes {
		return SubtitleResult{
			Action: ActionSkipped,
			Reason: fmt.Sprintf("字幕文件超过大小上限 (%d MB)", limitMB),
		}, nil
	}

	absRoot, absLocalDir, err := resolvePathUnderRoot(outputRoot, localDir)
	if err != nil {
		return SubtitleResult{}, err
	}
	_, absTarget, err := resolvePathUnderRoot(absRoot, filepath.Join(absLocalDir, cleanName))
	if err != nil {
		return SubtitleResult{}, err
	}

	unlock := lockTargetPath(absTarget)
	defer unlock()

	stat, statErr := os.Lstat(absTarget)
	exists := statErr == nil
	if exists {
		if stat.IsDir() {
			return SubtitleResult{}, fmt.Errorf("字幕目标路径是目录: %s", absTarget)
		}
		if stat.Mode()&os.ModeSymlink != 0 {
			return SubtitleResult{}, fmt.Errorf("拒绝覆盖符号链接字幕文件: %s", absTarget)
		}
		if size > 0 && stat.Size() == size {
			return SubtitleResult{
				Path:   absTarget,
				Action: ActionUnchanged,
				Bytes:  stat.Size(),
			}, nil
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return SubtitleResult{}, statErr
	}

	if acc == nil || strings.TrimSpace(fileID) == "" {
		return SubtitleResult{
			Path:   absTarget,
			Action: ActionSkipped,
			Reason: "存储客户端不支持读取或缺少文件 ID",
		}, nil
	}

	if dryRun {
		action := ActionCreated
		if exists {
			action = ActionUpdated
		}
		return SubtitleResult{
			Path:   absTarget,
			Action: action,
			Bytes:  size,
		}, nil
	}

	data, err := acc.DownloadBytes(ctx, fileID, maxBytes, dlOpts)
	if err != nil {
		return SubtitleResult{
			Path:   absTarget,
			Action: ActionSkipped,
		}, err
	}
	if int64(len(data)) > maxBytes {
		return SubtitleResult{
			Path:   absTarget,
			Action: ActionSkipped,
			Reason: fmt.Sprintf("字幕文件超过大小上限 (%d MB)", limitMB),
		}, nil
	}

	if exists {
		if existing, readErr := os.ReadFile(absTarget); readErr == nil && bytes.Equal(existing, data) {
			return SubtitleResult{
				Path:   absTarget,
				Action: ActionUnchanged,
				Bytes:  int64(len(data)),
			}, nil
		}
	}

	parentDir := filepath.Dir(absTarget)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return SubtitleResult{}, fmt.Errorf("创建字幕目录失败: %w", err)
	}
	if err := ensurePathNotEscapingBySymlink(absRoot, absTarget); err != nil {
		return SubtitleResult{}, err
	}

	if err := atomicWriteFile(absTarget, data, 0); err != nil {
		return SubtitleResult{}, err
	}

	action := ActionCreated
	if exists {
		action = ActionUpdated
	}
	if action == ActionCreated && onArtifact != nil {
		copied := make([]byte, len(data))
		copy(copied, data)
		onArtifact(absRoot, absTarget, copied)
	}

	return SubtitleResult{
		Path:   absTarget,
		Action: action,
		Bytes:  int64(len(data)),
	}, nil
}

func isSafeSingleFileName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\:*?"<>|`+"\x00") {
		return false
	}
	return true
}

func atomicWriteFile(absTarget string, data []byte, remoteMtime int64) error {
	parentDir := filepath.Dir(absTarget)
	tmp, err := os.CreateTemp(parentDir, ".kurakeep-strm-*.tmp")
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
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return fmt.Errorf("设置文件权限失败: %w", err)
	}
	if err := os.Rename(tmpPath, absTarget); err != nil {
		return fmt.Errorf("原子替换目标文件失败: %w", err)
	}
	cleanup = false

	if remoteMtime > 0 {
		ts := time.Unix(remoteMtime, 0)
		if err := os.Chtimes(absTarget, ts, ts); err != nil {
			return fmt.Errorf("对齐文件修改时间失败: %w", err)
		}
	}
	return nil
}
