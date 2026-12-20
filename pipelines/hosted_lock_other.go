//go:build !linux && !darwin

package pipelines

// Do not recover or dispatch without a verified exclusive volume lock.
func (*runRecords) lockWorker() bool { return false }
