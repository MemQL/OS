package build_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MemQL/OS/interface/web/app/build"
)

func TestBundleBuildsTheTestEntry(t *testing.T) {
	out, err := build.Bundle("test/all.test.ts", false)
	if err != nil {
		t.Fatalf("Bundle: %v", err)
	}
	if len(out.JS) == 0 {
		t.Fatal("no JavaScript")
	}
}

func TestBundleReportsASyntaxError(t *testing.T) {
	entry := filepath.Join(t.TempDir(), "broken.ts")
	if err := os.WriteFile(entry, []byte("const = ;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := build.Bundle(entry, false)
	if err == nil {
		t.Fatal("Bundle gave no error")
	}
	if !strings.Contains(err.Error(), "broken.ts:1:") {
		t.Fatalf("the error does not name the file and line 1: %v", err)
	}
}

func TestPolicy(t *testing.T) {
	want := "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; " +
		"connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	if got := build.Policy(); got != want {
		t.Fatalf("Policy() =\n%s\nwant\n%s", got, want)
	}
	if got := build.Policy("http://localhost:7431"); !strings.Contains(got, "connect-src 'self' http://localhost:7431;") {
		t.Fatalf("Policy(http://localhost:7431) = %s", got)
	}
}

func TestDirIsTheApp(t *testing.T) {
	if _, err := os.Stat(filepath.Join(build.Dir(), "package.json")); err != nil {
		t.Fatalf("Dir() %s holds no package.json: %v", build.Dir(), err)
	}
}
