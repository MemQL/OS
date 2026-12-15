package pieces

import (
	"math"
	"os/exec"
	"strings"
	"testing"
)

func TestIsID(t *testing.T) {
	long := "a" + strings.Repeat("b", 39)
	for id, want := range map[string]bool{
		"a": true, "visits": true, "a-1": true, long: true,
		"": false, "1a": false, "-a": false, "A": false, "a_b": false,
		"a b": false, "é": false, long + "b": false, "a\n": false,
	} {
		if got := isID(id); got != want {
			t.Errorf("isID(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestChars(t *testing.T) {
	for _, c := range []struct {
		s        string
		min, max int
		ok       bool
	}{
		{"abc", 1, 3, true},
		{"abcd", 1, 3, false},
		{"", 1, 3, false},
		{"", 0, 3, true},
		{"ñññ", 1, 3, true}, // six bytes, three characters
		{"ñññn", 1, 3, false},
		{"日本語", 3, 3, true},
	} {
		err := chars("the label", c.s, c.min, c.max)
		if (err == nil) != c.ok {
			t.Errorf("chars(%q, %d, %d) = %v, want ok %v", c.s, c.min, c.max, err, c.ok)
		}
		if err != nil && !strings.Contains(err.Error(), "the label") {
			t.Errorf("chars error %q does not name what it holds", err)
		}
	}
}

func TestFinite(t *testing.T) {
	for _, v := range []float64{0, -1.5, 1e300, math.MaxFloat64, math.SmallestNonzeroFloat64} {
		if err := finite("v", v); err != nil {
			t.Errorf("finite(%v) = %v", v, err)
		}
	}
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		err := finite("the value", v)
		if err == nil || !strings.Contains(err.Error(), "the value") {
			t.Errorf("finite(%v) = %v, want an error naming the value", v, err)
		}
	}
}

// The ids isID accepts are the ones the contents accept: both read the same
// form, so a piece's id can be a step's.
func TestIsIDMatchesTheContentsForm(t *testing.T) {
	if got, want := idPattern.String(), `^[a-z][a-z0-9-]{0,39}$`; got != want {
		t.Fatalf("idPattern = %s, want %s", got, want)
	}
}

// The package holds to the standard library, so any flow can make the data.
func TestPiecesImportOnlyTheStandardLibrary(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("pieces dependencies: %v: %s", err, out)
	}
	for _, path := range strings.Fields(string(out)) {
		first, _, _ := strings.Cut(path, "/")
		if path != "github.com/MemQL/OS/interface/pieces" && strings.Contains(first, ".") {
			t.Errorf("pieces depends on %s, which is not the standard library", path)
		}
	}
}
