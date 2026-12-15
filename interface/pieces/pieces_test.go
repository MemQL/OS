package pieces_test

import (
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/pieces"
)

// A role whose kind has no check yet takes no data, however good: nothing is
// drawn from data that nothing has read.
func TestARoleWithNoCheckRefusesAnyData(t *testing.T) {
	for _, role := range []string{"fields", "colour", ""} {
		for _, data := range []string{`{}`, `[]`, `null`, `{"period":"week","periods":[]}`} {
			err := pieces.Check(role, []byte(data))
			if err == nil || !strings.Contains(err.Error(), "no check") {
				t.Errorf("Check(%q, %s) = %v, want it refused for having no check", role, data, err)
			}
		}
	}
}

// Data that is not one JSON value is refused before any kind reads it.
func TestDataThatIsNotOneJSONValueIsRefused(t *testing.T) {
	for _, data := range []string{``, ` `, `{`, `{} {}`, `{}x`, `nul`, `{"a":1,}`, `[1 2]`, "\xff"} {
		err := pieces.Check("figures", []byte(data))
		if err == nil || !strings.Contains(err.Error(), "one JSON value") {
			t.Errorf("Check(figures, %q) = %v, want it refused as not one JSON value", data, err)
		}
	}
}
