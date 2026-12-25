package archive

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func nearestExistingDir(dir string) (string, error) {
	cleaned := strings.TrimSpace(dir)
	if cleaned == "" {
		return "", errors.New("目录路径为空")
	}
	abs, err := filepath.Abs(cleaned)
	if err != nil {
		return "", err
	}
	cur := abs
	for {
		info, err := os.Stat(cur)
		if err == nil {
			if info.IsDir() {
				return cur, nil
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				return "", fmt.Errorf("无法定位有效目录: %s", dir)
			}
			cur = parent
			continue
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		cur = parent
	}
}
