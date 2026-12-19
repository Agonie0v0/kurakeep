//go:build windows

package storage

import (
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	modKernel32              = syscall.NewLazyDLL("kernel32.dll")
	procGetDriveTypeW        = modKernel32.NewProc("GetDriveTypeW")
	procGetVolumeInformation = modKernel32.NewProc("GetVolumeInformationW")

	winMountCacheMu sync.Mutex
	winMountCache   = map[string]winMountCacheEntry{}
)

type winMountCacheEntry struct {
	isCloud bool
	at      time.Time
}

func extractWindowsDriveRoot(p string) string {
	s := strings.TrimSpace(p)
	if strings.HasPrefix(s, `\\?\`) {
		s = strings.TrimPrefix(s, `\\?\`)
	}
	vol := filepath.VolumeName(s)
	if len(vol) == 2 && vol[1] == ':' {
		return strings.ToUpper(vol) + `\`
	}
	return ""
}

func isWindowsCloudOrNetworkPath(p string) bool {
	root := extractWindowsDriveRoot(p)
	if root == "" {
		return false
	}
	now := procMountsNow()
	winMountCacheMu.Lock()
	if ent, ok := winMountCache[root]; ok && now.Sub(ent.at) < procMountsCacheTTL {
		winMountCacheMu.Unlock()
		return ent.isCloud
	}
	winMountCacheMu.Unlock()

	isCloud := probeWindowsDriveRoot(root)
	winMountCacheMu.Lock()
	winMountCache[root] = winMountCacheEntry{isCloud: isCloud, at: now}
	winMountCacheMu.Unlock()
	return isCloud
}

func probeWindowsDriveRoot(root string) bool {
	rootPtr, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return false
	}
	dt, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(rootPtr)))
	runtime.KeepAlive(rootPtr)
	driveType := uint32(dt)
	if driveType == winDriveRemote {
		return true
	}
	var volBuf [261]uint16
	var fsBuf [261]uint16
	r1, _, _ := procGetVolumeInformation.Call(
		uintptr(unsafe.Pointer(rootPtr)),
		uintptr(unsafe.Pointer(&volBuf[0])),
		uintptr(len(volBuf)),
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&fsBuf[0])),
		uintptr(len(fsBuf)),
	)
	runtime.KeepAlive(rootPtr)
	runtime.KeepAlive(&volBuf)
	runtime.KeepAlive(&fsBuf)
	if r1 == 0 {
		return false
	}
	volName := syscall.UTF16ToString(volBuf[:])
	fsName := syscall.UTF16ToString(fsBuf[:])
	return isWindowsCloudOrNetworkMount(driveType, volName, fsName)
}
