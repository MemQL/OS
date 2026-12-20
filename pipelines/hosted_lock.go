//go:build linux || darwin

package pipelines

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// An exclusive NFS lock requires a writable file descriptor. Keep it open
// alongside the record directory through dispatch and shutdown cleanup.
func (s *runRecords) lockWorker() bool {
	if s.lock != nil {
		return false
	}
	fd, err := unix.Openat(int(s.dir.Fd()), ".dispatch.lock", unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	if err != nil {
		return false
	}
	f := os.NewFile(uintptr(fd), ".dispatch.lock")
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || !ownedRecords(info) || syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return false
	}
	s.lock = f
	return true
}
