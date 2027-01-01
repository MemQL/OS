package cockpit

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"strings"
	"sync"

	"github.com/MemQL/OS/fleet/machine/contract"
)

// Release is the release this node hands out. Older bundles without a stamp
// remain installable, but their release is unknown.
func Release() string { return bundledRelease() }

var bundledRelease = sync.OnceValue(func() string { return release(built) })

func release(in fs.FS) string {
	const version = contract.CockpitVersion
	if in == nil || !regexp.MustCompile(`^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){2}$`).MatchString(version) {
		return ""
	}
	stamp, err := fs.ReadFile(in, "program/release")
	if err != nil || !strings.HasPrefix(string(stamp), version+"\n") {
		return ""
	}
	// Reproduce build-cockpit.sh's exact stamp, including names and order.
	var expected strings.Builder
	fmt.Fprintln(&expected, version)
	for _, build := range builds {
		f, err := in.Open(file(build))
		if err != nil {
			return ""
		}
		h := sha256.New()
		n, err := io.Copy(h, f)
		if f.Close() != nil || err != nil || n == 0 {
			return ""
		}
		fmt.Fprintf(&expected, "%x  %s.gz\n", h.Sum(nil), build)
	}
	if string(stamp) != expected.String() {
		return ""
	}
	return version
}
