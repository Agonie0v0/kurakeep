package api

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type localDirEntry struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Selectable bool   `json:"selectable"`
}

type localDirListResponse struct {
	Current              string          `json:"current"`
	Parent               string          `json:"parent"`
	IsRoot               bool            `json:"is_root"`
	CanSelect            bool            `json:"can_select"`
	SelectDisabledReason string          `json:"select_disabled_reason,omitempty"`
	CanMkdir             bool            `json:"can_mkdir"`
	FallbackFrom         string          `json:"fallback_from,omitempty"`
	Items                []localDirEntry `json:"items"`
}

type localDirCreateResponse struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	Selectable bool   `json:"selectable"`
}

func checkForbiddenLocalBrowsePath(rawPath, dataDir string) (string, bool) {
	if strings.ContainsRune(rawPath, 0) {
		return "目录路径包含非法空字符", true
	}
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", false
	}
	if matched, bad := matchForbiddenPosixSystemDir(trimmed); bad && matched != "/" {
		return fmt.Sprintf("禁止访问系统敏感目录 (%s)", matched), true
	}

	absPath, err := filepath.Abs(trimmed)
	if err != nil {
		return "", false
	}
	absPath = filepath.Clean(absPath)
	if matched, bad := matchForbiddenPosixSystemDir(filepath.ToSlash(absPath)); bad && matched != "/" {
		return fmt.Sprintf("禁止访问系统敏感目录 (%s)", matched), true
	}

	realPath := evalSymlinksBestEffort(absPath)
	if matched, bad := matchForbiddenPosixSystemDir(filepath.ToSlash(realPath)); bad && matched != "/" {
		return fmt.Sprintf("禁止访问系统敏感目录 (%s)", matched), true
	}

	if strings.TrimSpace(dataDir) != "" {
		if absData, dErr := filepath.Abs(strings.TrimSpace(dataDir)); dErr == nil {
			absData = filepath.Clean(absData)
			realData := evalSymlinksBestEffort(absData)
			if isWithinOSDir(absData, absPath) ||
				isWithinOSDir(realData, realPath) ||
				isWithinOSDir(absData, realPath) ||
				isWithinOSDir(realData, absPath) {
				return "禁止访问服务器数据目录", true
			}
		}
	}
	return "", false
}

func isLocalSystemRoot(p string) bool {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return true
	}
	if isWindowsDriveRootSyntax(trimmed) {
		return true
	}
	cleaned := filepath.Clean(trimmed)
	if filepath.Dir(cleaned) == cleaned {
		return true
	}
	realPath := evalSymlinksBestEffort(cleaned)
	return filepath.Dir(realPath) == realPath
}

func normalizeLocalInputPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if runtime.GOOS == "windows" && len(trimmed) == 2 && isWindowsDriveRootSyntax(trimmed) {
		return strings.ToUpper(trimmed[:1]) + `:\`
	}
	return trimmed
}

func listWindowsDriveRoots(fallbackFrom string) localDirListResponse {
	items := make([]localDirEntry, 0, 8)
	for ch := 'C'; ch <= 'Z'; ch++ {
		root := string(ch) + `:\`
		if st, err := os.Stat(root); err == nil && st.IsDir() {
			items = append(items, localDirEntry{
				Name:       root,
				Path:       root,
				Selectable: false,
			})
		}
	}
	return localDirListResponse{
		Current:              "",
		Parent:               "",
		IsRoot:               true,
		CanSelect:            false,
		SelectDisabledReason: "请先进入具体磁盘并选择子目录",
		CanMkdir:             false,
		FallbackFrom:         fallbackFrom,
		Items:                items,
	}
}

func validateLocalDirName(name string) error {
	if name == "" {
		return errors.New("目录名称不能为空")
	}
	if name == "." || name == ".." {
		return errors.New("目录名称不能为 . 或 ..")
	}
	if strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
		return errors.New("目录名称不能包含路径分隔符或空字符")
	}
	if strings.ContainsAny(name, `<>:"|?*`) {
		return errors.New(`目录名称不能包含非法字符 (< > : " | ? *)`)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return errors.New("目录名称不能包含控制字符")
		}
	}
	if filepath.Base(name) != name {
		return errors.New("目录名称无效")
	}
	return nil
}

func (s *Server) handleListLocalDirs(w http.ResponseWriter, r *http.Request) {
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	fallback := parseQueryBool(r.URL.Query().Get("fallback"))
	dataDir := s.dbDataDir()

	var (
		target       string
		fallbackFrom string
	)

	if rawPath == "" {
		if runtime.GOOS == "windows" {
			writeJSON(w, http.StatusOK, listWindowsDriveRoots(""))
			return
		}
		target = "/"
	} else {
		if strings.ContainsRune(rawPath, 0) {
			writeError(w, http.StatusBadRequest, "目录路径包含非法空字符")
			return
		}
		if matched, bad := matchForbiddenPosixSystemDir(rawPath); bad && matched != "/" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("禁止访问系统敏感目录 (%s)", matched))
			return
		}

		normalized := normalizeLocalInputPath(rawPath)
		if !filepath.IsAbs(normalized) {
			if !fallback {
				writeError(w, http.StatusBadRequest, "目录路径必须为绝对路径")
				return
			}
			if runtime.GOOS == "windows" {
				writeJSON(w, http.StatusOK, listWindowsDriveRoots(rawPath))
				return
			}
			target = "/"
			fallbackFrom = rawPath
		} else {
			target = filepath.Clean(normalized)
			if reason, forbidden := checkForbiddenLocalBrowsePath(target, dataDir); forbidden {
				writeError(w, http.StatusBadRequest, reason)
				return
			}

			st, err := os.Stat(target)
			if err != nil || !st.IsDir() {
				if !fallback {
					if err == nil && !st.IsDir() {
						writeError(w, http.StatusBadRequest, fmt.Sprintf("指定路径不是目录: %s", target))
						return
					}
					if errors.Is(err, fs.ErrNotExist) {
						writeError(w, http.StatusBadRequest, fmt.Sprintf("目录不存在: %s", target))
						return
					}
					if errors.Is(err, fs.ErrPermission) {
						writeError(w, http.StatusForbidden, fmt.Sprintf("无权限访问目录: %s", target))
						return
					}
					writeError(w, http.StatusBadRequest, fmt.Sprintf("无法访问目录: %v", err))
					return
				}

				fallbackFrom = rawPath
				cur := target
				found := false
				for {
					parent := filepath.Dir(cur)
					if parent == cur {
						if _, bad := checkForbiddenLocalBrowsePath(cur, dataDir); !bad {
							if st2, err2 := os.Stat(cur); err2 == nil && st2.IsDir() {
								target = cur
								found = true
							}
						}
						break
					}
					cur = parent
					if _, bad := checkForbiddenLocalBrowsePath(cur, dataDir); bad {
						break
					}
					if st2, err2 := os.Stat(cur); err2 == nil && st2.IsDir() {
						target = cur
						found = true
						break
					}
				}
				if !found {
					if runtime.GOOS == "windows" {
						writeJSON(w, http.StatusOK, listWindowsDriveRoots(fallbackFrom))
						return
					}
					target = "/"
				}
			}
		}
	}

	if reason, forbidden := checkForbiddenLocalBrowsePath(target, dataDir); forbidden {
		writeError(w, http.StatusBadRequest, reason)
		return
	}

	entries, err := os.ReadDir(target)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			writeError(w, http.StatusForbidden, fmt.Sprintf("无权限读取目录: %s", target))
			return
		}
		writeError(w, http.StatusBadRequest, fmt.Sprintf("读取目录失败: %v", err))
		return
	}

	current := filepath.Clean(target)
	items := make([]localDirEntry, 0, len(entries))
	for _, de := range entries {
		name := de.Name()
		childPath := filepath.Join(current, name)
		isDir := de.IsDir()
		if !isDir {
			if de.Type()&fs.ModeSymlink == 0 {
				continue
			}
			st, statErr := os.Stat(childPath)
			if statErr != nil || !st.IsDir() {
				continue
			}
		}
		if _, forbidden := checkForbiddenLocalBrowsePath(childPath, dataDir); forbidden {
			continue
		}
		items = append(items, localDirEntry{
			Name:       name,
			Path:       childPath,
			Selectable: validateLocalPathBoundary(childPath, "目录", dataDir) == nil,
		})
	}

	sort.Slice(items, func(i, j int) bool {
		li := strings.ToLower(items[i].Name)
		lj := strings.ToLower(items[j].Name)
		if li != lj {
			return li < lj
		}
		return items[i].Name < items[j].Name
	})

	var (
		parent string
		isRoot bool
	)
	if runtime.GOOS == "windows" {
		if filepath.Dir(current) == current {
			parent = ""
			isRoot = false
		} else {
			parent = filepath.Dir(current)
			isRoot = false
		}
	} else {
		if current == "/" || filepath.Dir(current) == current {
			parent = ""
			isRoot = true
		} else {
			parent = filepath.Dir(current)
			isRoot = false
		}
	}

	selErr := validateLocalPathBoundary(current, "目录", dataDir)
	canSelect := selErr == nil
	selectDisabledReason := ""
	if selErr != nil {
		if isLocalSystemRoot(current) {
			selectDisabledReason = "不能选择系统根目录，请进入或新建子目录"
		} else {
			selectDisabledReason = selErr.Error()
		}
	}

	writeJSON(w, http.StatusOK, localDirListResponse{
		Current:              current,
		Parent:               parent,
		IsRoot:               isRoot,
		CanSelect:            canSelect,
		SelectDisabledReason: selectDisabledReason,
		CanMkdir:             true,
		FallbackFrom:         fallbackFrom,
		Items:                items,
	})
}

func (s *Server) handleCreateLocalDir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Parent string `json:"parent"`
		Name   string `json:"name"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	parentRaw := strings.TrimSpace(req.Parent)
	if parentRaw == "" {
		writeError(w, http.StatusBadRequest, "父目录路径不能为空")
		return
	}
	if strings.ContainsRune(parentRaw, 0) {
		writeError(w, http.StatusBadRequest, "父目录路径包含非法空字符")
		return
	}
	if matched, bad := matchForbiddenPosixSystemDir(parentRaw); bad && matched != "/" {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("禁止在系统敏感目录内创建目录 (%s)", matched))
		return
	}

	normalizedParent := normalizeLocalInputPath(parentRaw)
	if !filepath.IsAbs(normalizedParent) {
		writeError(w, http.StatusBadRequest, "父目录路径必须为绝对路径")
		return
	}
	absParent, err := filepath.Abs(normalizedParent)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("父目录路径无效: %v", err))
		return
	}
	absParent = filepath.Clean(absParent)

	dataDir := s.dbDataDir()
	if reason, forbidden := checkForbiddenLocalBrowsePath(absParent, dataDir); forbidden {
		writeError(w, http.StatusBadRequest, reason)
		return
	}

	st, err := os.Stat(absParent)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("父目录不存在: %s", absParent))
			return
		}
		if errors.Is(err, fs.ErrPermission) {
			writeError(w, http.StatusForbidden, fmt.Sprintf("无权限访问父目录: %s", absParent))
			return
		}
		writeError(w, http.StatusBadRequest, fmt.Sprintf("无法访问父目录: %v", err))
		return
	}
	if !st.IsDir() {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("父路径不是目录: %s", absParent))
		return
	}

	// Re-check resolved parent symlink target after confirming existence.
	if reason, forbidden := checkForbiddenLocalBrowsePath(absParent, dataDir); forbidden {
		writeError(w, http.StatusBadRequest, reason)
		return
	}

	name := strings.TrimSpace(req.Name)
	if err := validateLocalDirName(name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	target := filepath.Join(absParent, name)
	if err := validateLocalPathBoundary(target, "新建目录", dataDir); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if reason, forbidden := checkForbiddenLocalBrowsePath(target, dataDir); forbidden {
		writeError(w, http.StatusBadRequest, reason)
		return
	}

	if existing, lerr := os.Lstat(target); lerr == nil {
		if existing.IsDir() {
			writeError(w, http.StatusConflict, "同名目录已存在")
		} else {
			writeError(w, http.StatusConflict, "同名文件已存在")
		}
		return
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		if errors.Is(lerr, fs.ErrPermission) {
			writeError(w, http.StatusForbidden, fmt.Sprintf("无权限访问目标路径: %s", target))
			return
		}
		writeError(w, http.StatusBadRequest, fmt.Sprintf("检查目标路径失败: %v", lerr))
		return
	}

	if err := os.Mkdir(target, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			writeError(w, http.StatusConflict, "同名目录已存在")
			return
		}
		if errors.Is(err, fs.ErrPermission) {
			writeError(w, http.StatusForbidden, fmt.Sprintf("无权限创建目录: %v", err))
			return
		}
		writeError(w, http.StatusBadRequest, fmt.Sprintf("创建目录失败: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, localDirCreateResponse{
		Path:       target,
		Name:       name,
		Selectable: true,
	})
}
