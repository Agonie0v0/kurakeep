//go:build !windows

package storage

func isWindowsCloudOrNetworkPath(string) bool {
	return false
}
