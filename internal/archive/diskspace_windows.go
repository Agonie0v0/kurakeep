//go:build windows

package archive

import "golang.org/x/sys/windows"

// FreeSpaceBytes returns the available disk space (in bytes) for dir,
// walking up to the nearest existing ancestor directory when dir does not yet exist.
func FreeSpaceBytes(dir string) (uint64, error) {
	target, err := nearestExistingDir(dir)
	if err != nil {
		return 0, err
	}
	ptr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return 0, err
	}
	var freeBytesAvailable, totalNumberOfBytes, totalNumberOfFreeBytes uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &freeBytesAvailable, &totalNumberOfBytes, &totalNumberOfFreeBytes); err != nil {
		return 0, err
	}
	return freeBytesAvailable, nil
}
