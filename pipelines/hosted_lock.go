//go:build linux || darwin

package pipelines

import "syscall"

// Closing the original directory descriptor releases the lock even on exit.
func (s *runRecords) lockWorker() bool {
	return syscall.Flock(int(s.dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}
