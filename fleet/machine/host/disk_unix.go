//go:build unix

package host

import (
	"errors"
	"path/filepath"
	"syscall"
)

// Room is what is free on the disk that a folder is on, or will be. Where this person
// may not look, the folder above it says so.
func Room(path string) (uint64, error) {
	if !filepath.IsAbs(path) {
		return 0, errors.New("model directory must be absolute")
	}
	var stats syscall.Statfs_t
	for {
		err := syscall.Statfs(path, &stats)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.EACCES) || path == "/" {
			return 0, errors.New("cannot measure model volume")
		}
		path = filepath.Dir(path)
	}
	size := uint64(stats.Bsize)
	if size == 0 || stats.Bavail > ^uint64(0)/size {
		return 0, errors.New("invalid model volume reading")
	}
	return size * stats.Bavail, nil
}
