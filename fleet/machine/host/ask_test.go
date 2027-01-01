package host

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A graphics card is not asked for at every look. A driver that somebody installs is
// found all the same, and at once by whoever asks anew.
func TestWhatIsRememberedOfAProgram(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(t.TempDir(), "nvidia-smi.exe")
	var r remembered
	check := func(what string, works bool) {
		t.Helper()
		if said, err := r.ask(t.Context(), program, "-test.run=^$"); (err == nil && said != "") != works {
			t.Errorf("%s: it says %q (%v)", what, said, err)
		}
	}
	later := func(minutes time.Duration) { r.at = r.at.Add(-minutes * time.Minute) }

	check("no driver is there", false)
	copied, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, copied, 0700); err != nil {
		t.Fatal(err)
	}
	check("a moment later", false)
	later(2)
	check("two minutes later", true)
	if err := os.Remove(program); err != nil {
		t.Fatal(err)
	}
	later(2)
	check("it still knows it", true)
	r.forget()
	check("it asks anew", false)
}
