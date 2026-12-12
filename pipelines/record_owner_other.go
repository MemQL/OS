//go:build !unix

package pipelines

import "os"

// Do not start jobs without a supported check of the record directory owner.
func ownedRecords(os.FileInfo) bool { return false }
