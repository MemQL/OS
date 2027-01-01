//go:build unix

package local

import (
	"os"
	"syscall"
)

// owned is whether it is this person's, under this name only.
func owned(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && (info.IsDir() || st.Nlink == 1) && int(st.Uid) == os.Getuid()
}

func private(info os.FileInfo) bool { return owned(info) && info.Mode().Perm()&0077 == 0 }

// alone has nothing to do here: the folder's mode says it.
func alone(string) error { return nil }

func open(path string, flags int) (*os.File, error) {
	return os.OpenFile(path, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
}

func lock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

// place moves a finished file to its name, in one step.
func place(from, to string, replace bool) error {
	if replace {
		return os.Rename(from, to)
	}
	return os.Link(from, to)
}
