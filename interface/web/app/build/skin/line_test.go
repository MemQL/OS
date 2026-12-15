package skin

import (
	"testing"

	"github.com/MemQL/OS/interface/look"
)

// The checker counts a var() of the look's line as the most a look may set
// it: the one bound the looks are held to.
func TestTheLineIsTheLooksBound(t *testing.T) {
	if got := lookLengths["--mi-line"]; got != look.MaxLine {
		t.Errorf("the checker counts a look's line as %vpx; the looks' bound is %dpx", got, look.MaxLine)
	}
}
