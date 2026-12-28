package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/OS/artifacts"
)

// underMake is the small repository with this one's Makefile, and the command as make
// runs it there. The program is built once and stands where go does.
func underMake(t *testing.T) (root string, run func(line, env []string) (string, error)) {
	t.Helper()
	root = repository(t)
	files := map[string]string{}
	for _, name := range []string{"Makefile", "scripts/moved.txt", "interface/web/app/package-lock.json", "artifacts/testdata/browser/package-lock.json"} {
		text, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = string(text)
	}
	program, standIn := filepath.Join(t.TempDir(), "os-artifact"), filepath.Join(t.TempDir(), "go")
	if out, err := exec.Command("go", "build", "-o", program, ".").CombinedOutput(); err != nil {
		t.Fatalf("build the program: %v: %s", err, out)
	}
	if err := os.WriteFile(standIn, []byte("#!/bin/sh\nshift 2\nexec '"+program+"' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, func(line, env []string) (string, error) {
		cmd := exec.Command("make", append([]string{"GO=" + standIn}, line...)...)
		cmd.Dir = root
		cmd.Env = append(slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "MAKE") }), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
}

// left is every file in the repository that was not there before.
func left(t *testing.T, root string, before map[string]bool) (names []string) {
	t.Helper()
	for name := range there(t, root) {
		if !before[name] {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func there(t *testing.T, root string) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			name, _ := filepath.Rel(root, path)
			names[filepath.ToSlash(name)] = true
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// awkward are names in which make or a shell would find something to do.
var awkward = []string{
	"A $5 shop", "Cash$$", "$", "a$", "${HOME}", "$(CONNECTOR)", "$(shell touch pwned)x", "`touch pwned`", "$(touch pwned)",
	"a; touch pwned", "a | b && c > pwned", `Joe's "best"`, `'; touch pwned; '`, `a\b\\`, `\`, `ends\`, "#1 \\# shop", "= a := b", "100%", "~", "</script>", "ليلى",
}

// A name is often somebody else's words. It is on the page as it was typed, whichever
// way it was given, and nothing in it is done.
func TestMakeHandsANameOnAsItWasTyped(t *testing.T) {
	root, run := underMake(t)
	pages, err := artifacts.Pages(filepath.Join(root, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	const made = "bin/artifacts/second/work/two/"
	before := there(t, root)
	before[made+"index.html"], before[made+"instance.js"] = true, true
	which := []string{"APP=work", "NAME=two"}
	for _, name := range awkward {
		given := []string{"CONNECTOR=" + name, "ASSISTANT=" + name}
		want := t.TempDir()
		if _, err := pages[2].PutTogether(artifacts.Instance{Connector: name, Assistant: name}, want); err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		wanted, _ := os.ReadFile(filepath.Join(want, "instance.js"))
		for how, args := range map[string][2][]string{
			"after make":  {slices.Concat([]string{"artifact"}, which, given), nil},
			"before make": {[]string{"artifact"}, slices.Concat(which, given)},
		} {
			if err := os.RemoveAll(filepath.Join(root, "bin")); err != nil {
				t.Fatal(err)
			}
			out, err := run(args[0], args[1])
			got, _ := os.ReadFile(filepath.Join(root, made, "instance.js"))
			if err != nil || string(got) != string(wanted) {
				t.Errorf("%q %s: %v\n%s\nthe page has\n%s", name, how, err, out, got)
			}
			if more := left(t, root, before); len(more) > 0 {
				t.Fatalf("%q %s was run: there is %q", name, how, more)
			}
		}
	}
}

// Which page is meant is held to the pages that are there, and is not run either.
func TestMakeRunsNothingInWhichPageIsMeant(t *testing.T) {
	root, run := underMake(t)
	before := there(t, root)
	for _, target := range []string{"artifact", "artifact-preview"} {
		for _, name := range awkward {
			out, err := run([]string{target, "BY=" + name, "APP=" + name, "NAME=" + name, "CONNECTOR=a", "ASSISTANT=b"}, nil)
			if err == nil || !strings.Contains(out, "say which page") {
				t.Errorf("%s of %q: %v\n%s", target, name, err, out)
			}
			if more := left(t, root, before); len(more) > 0 {
				t.Fatalf("%s of %q was run: there is %q", target, name, more)
			}
		}
	}
}

// make takes a blank at the beginning of a name away before anything can read it, so
// the name on the page would be another one than was typed.
func TestANameThatMakeWouldChangeIsRefused(t *testing.T) {
	root, run := underMake(t)
	before := there(t, root)
	for _, blank := range []string{" ", "\t", "  "} {
		for _, which := range []string{"CONNECTOR", "ASSISTANT"} {
			given := map[string]string{"CONNECTOR": "MemQL", "ASSISTANT": "Helper"}
			given[which] = blank + given[which]
			names := []string{"CONNECTOR=" + given["CONNECTOR"], "ASSISTANT=" + given["ASSISTANT"]}
			for how, args := range map[string][2][]string{
				"after make":  {append([]string{"artifact", "APP=work", "NAME=two"}, names...), nil},
				"before make": {[]string{"artifact", "APP=work", "NAME=two"}, names},
			} {
				out, err := run(args[0], args[1])
				if err == nil || !strings.Contains(out, "blank") {
					t.Errorf("%q %s: %v\n%s", names, how, err, out)
				}
				if more := left(t, root, before); len(more) > 0 {
					t.Fatalf("%q %s: something was put together: %q", names, how, more)
				}
			}
		}
	}
}
