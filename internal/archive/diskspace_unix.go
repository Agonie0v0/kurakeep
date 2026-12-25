//go:build !windows

package archive

import "syscall"

// FreeSpaceBytes returns the available disk space (in bytes) for dir,
// walking up to the nearest existing ancestor directory when dir does not yet exist.
func FreeSpaceBytes(dir string) (uint64, error) {
	target, err := nearestExistingDir(dir)
	if err != nil {
		return 0, err
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(target, &stat); err != nil {
		return 0, err
	}
	if stat.Bavail == 0 || int64(stat.Bsize) <= 0 {
		return 0, nil
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize), nil
}
