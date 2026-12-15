package pieces

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"os/exec"
	"path/filepath"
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

func TestValue(t *testing.T) {
	one := 1.5
	if err := value("v", nil); err != nil {
		t.Errorf("value(nil) = %v, want nil: a missing value is allowed", err)
	}
	if err := value("v", &one); err != nil {
		t.Errorf("value(1.5) = %v", err)
	}
	nan := math.NaN()
	if err := value("the value before", &nan); err == nil || !strings.Contains(err.Error(), "the value before") {
		t.Errorf("value(NaN) = %v, want an error naming the value", err)
	}
}

func TestFirstError(t *testing.T) {
	a, b := errors.New("a"), errors.New("b")
	if err := firstError(); err != nil {
		t.Errorf("firstError() = %v", err)
	}
	if err := firstError(nil, a, b); err != a {
		t.Errorf("firstError(nil, a, b) = %v, want a", err)
	}
}

// The checks every kind shares are declared in pieces.go, so a kind built
// beside another finds them there and writes none of its own.
func TestSharedCheckHelpersLiveInPiecesGo(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	where := map[string]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
				where[fn.Name.Name] = f
			}
		}
	}
	for _, name := range []string{"isID", "newID", "chars", "finite", "value", "amount", "firstError"} {
		if where[name] != "pieces.go" {
			t.Errorf("%s is declared in %q, want pieces.go", name, where[name])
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
