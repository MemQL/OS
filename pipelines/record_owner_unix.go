//go:build unix

package pipelines

import (
	"os"
	"syscall"
)

func ownedRecords(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}
