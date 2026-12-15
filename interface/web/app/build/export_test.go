package build

import (
	"testing"

	"github.com/MemQL/OS/interface/web/app/build/skin"
)

// SkipTheWrittenCheck makes Skin check only the bytes it serves, for the
// test's length: it shows that check refuses on its own.
func SkipTheWrittenCheck(t *testing.T) {
	was := checkWritten
	checkWritten = func(string, []byte) []skin.Problem { return nil }
	t.Cleanup(func() { checkWritten = was })
}
