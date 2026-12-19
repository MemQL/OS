package repo

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"
)

// The program a person runs on their own machine lives in fleet/machine. It
// imports nothing of the engine and nothing of the rest of this repository,
// so that it can move to a repository of its own as a copy, and so that
// what runs on a person's machine can be read without reading the engine.
const (
	machineDir     = "fleet/machine"
	machineImport  = "github.com/MemQL/OS/fleet/machine"
	projectImports = "github.com/MemQL/"
)

// TestFleetMachineStandsAlone reads every Go file under fleet/machine, for
// every system and with its tests, and then asks the Go tool for everything
// those packages are built from.
func TestFleetMachineStandsAlone(t *testing.T) {
	files, problems, err := machineImports(os.DirFS("../.."), machineDir)
	if err != nil {
		t.Fatalf("read %s: %v", machineDir, err)
	}
	if files == 0 {
		t.Fatalf("%s holds no Go file: the rule has nothing to keep", machineDir)
	}
	for _, p := range problems {
		t.Error(p)
	}

	cmd := exec.Command("go", "list", "-deps", "-test", "-f", "{{.ImportPath}}", "./"+machineDir+"/...")
	cmd.Dir = "../.."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("what %s is built from: %v: %s", machineDir, err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		// A package built for a test is listed as "path [the test's path]".
		path, _, _ := strings.Cut(strings.TrimSpace(line), " ")
		if outsideMachine(strings.TrimSuffix(path, ".test")) {
			t.Errorf("%s is built from %s", machineDir, path)
		}
	}
}

// TestTheStandAloneRuleCatchesWhatItIsFor runs the check on files that keep
// the rule and on files that break it.
func TestTheStandAloneRuleCatchesWhatItIsFor(t *testing.T) {
	file := func(imports ...string) *fstest.MapFile {
		src := "package x\n\n// It never imports \"github.com/MemQL/Engine/core\".\nimport (\n"
		for _, path := range imports {
			src += "\t\"" + path + "\"\n"
		}
		return &fstest.MapFile{Data: []byte(src + ")\n")}
	}
	for _, tc := range []struct {
		name string
		path string
		file *fstest.MapFile
		want string // a phrase the one problem must hold; "" means no problem
	}{
		{"the standard library and its own packages", "fleet/machine/a/a.go",
			file("context", "net/http", "github.com/MemQL/OS/fleet/machine/modelcall"), ""},
		{"a library from elsewhere", "fleet/machine/a/a.go", file("github.com/santhosh-tekuri/jsonschema/v5"), ""},
		{"the engine", "fleet/machine/a/a.go", file("github.com/MemQL/Engine/core"), "github.com/MemQL/Engine/core"},
		{"the engine's root", "fleet/machine/a/a.go", file("github.com/MemQL/Engine"), "github.com/MemQL/Engine"},
		{"the interface", "fleet/machine/a/a.go", file("github.com/MemQL/OS/interface/screen"), "github.com/MemQL/OS/interface/screen"},
		{"the Fleet app itself", "fleet/machine/a/a.go", file("github.com/MemQL/OS/fleet"), "github.com/MemQL/OS/fleet"},
		{"a folder whose name only begins the same", "fleet/machine/a/a.go", file("github.com/MemQL/OS/fleet/machinery"), "github.com/MemQL/OS/fleet/machinery"},
		{"a test", "fleet/machine/a/a_test.go", file("github.com/MemQL/Engine/core"), "a_test.go"},
		{"a file for another system", "fleet/machine/a/a_linux.go", file("github.com/MemQL/Engine/core"), "a_linux.go"},
		{"a file outside the folder", "fleet/store.go", file("github.com/MemQL/Engine/core"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files, problems, err := machineImports(fstest.MapFS{tc.path: tc.file}, machineDir)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if len(problems) != 0 {
					t.Fatalf("want no problem, got %q", problems)
				}
				return
			}
			if files != 1 || len(problems) != 1 || !strings.Contains(problems[0], tc.want) {
				t.Fatalf("want one problem holding %q in one file, got %q in %d files", tc.want, problems, files)
			}
		})
	}
}

// machineImports returns how many Go files dir holds and each import in them
// that reaches outside dir into the project.
func machineImports(root fs.FS, dir string) (files int, problems []string, err error) {
	if _, err := fs.Stat(root, dir); err != nil {
		return 0, nil, nil // no folder yet: nothing to read
	}
	err = fs.WalkDir(root, dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		src, err := fs.ReadFile(root, path)
		if err != nil {
			return err
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, src, parser.ImportsOnly)
		if err != nil {
			return err
		}
		files++
		for _, spec := range parsed.Imports {
			if imported := strings.Trim(spec.Path.Value, "\"`"); outsideMachine(imported) {
				problems = append(problems, fmt.Sprintf("%s imports %s: the machine program imports nothing of the engine or of the rest of this repository", path, imported))
			}
		}
		return nil
	})
	return files, problems, err
}

// outsideMachine reports whether the import path is the project's but not the
// machine program's own.
func outsideMachine(path string) bool {
	if !strings.HasPrefix(path, projectImports) {
		return false
	}
	return path != machineImport && !strings.HasPrefix(path, machineImport+"/")
}
