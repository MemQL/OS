package repo

import (
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// The interface's behaviour packages hold what an interface does whoever
// draws its screens: loading and paging, shared and live reads, repeated
// actions, a session's lifetime, prepared results, sign-in policy, and the
// browser's part of these. They draw nothing. An interface written by hand
// is built on them as much as a generated one, so they are built from
// nothing else in this repository: not from the screens generated here, and
// not from whatever generates screens next.
//
// behaviourFolders are the folders they are made of: the packages, the two
// small packages those use, and the test that runs the browser's part in a
// browser. A folder's own Go files belong to it and nothing below it does:
// the page under interface/web/app is not theirs, to import or to embed.
// Every package of this repository they import is in the list, so nothing
// else reaches them through another package. A package they come to need is
// added here on purpose, and is then held to the same rule.
var behaviourFolders = []string{
	"interface/access",
	"interface/action",
	"interface/cache",
	"interface/events",
	"interface/internal/snapshotjson",
	"interface/loading",
	"interface/pagination",
	"interface/response",
	"interface/signin",
	"interface/web",
	"interface/web/testdata/browser",
	"internal/publicerror",
}

// thisRepository begins the import path of each package of this repository.
const thisRepository = "github.com/MemQL/OS"

// TestInterfaceBehaviourStandsAlone reads every Go file of the behaviour
// packages, with its tests. It reads the files rather than asking the Go
// tool, which answers for one system at a time: part of them is built only
// for a browser.
func TestInterfaceBehaviourStandsAlone(t *testing.T) {
	problems, err := behaviourProblems(os.DirFS("../.."), behaviourFolders)
	if err != nil {
		t.Fatalf("read the behaviour packages: %v", err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}

// TestTheBehaviourRuleCatchesWhatItIsFor runs the check on files that keep
// the rule and on files that break it.
func TestTheBehaviourRuleCatchesWhatItIsFor(t *testing.T) {
	folders := []string{"interface/cache", "interface/web"}
	file := func(imports ...string) *fstest.MapFile {
		src := "package x\n\n// It never imports \"github.com/MemQL/OS/interface/screen\".\nimport (\n"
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
		{"the standard library and its own packages", "interface/web/a.go",
			file("context", "syscall/js", "github.com/MemQL/OS/interface/cache"), ""},
		{"a library from elsewhere", "interface/web/a.go", file("golang.org/x/sync/errgroup"), ""},
		{"the engine", "interface/web/a.go", file("github.com/MemQL/Engine/core"), ""},
		{"a package that draws screens", "interface/web/a.go", file("github.com/MemQL/OS/interface/screen"), "imports github.com/MemQL/OS/interface/screen:"},
		{"the page below one of its own folders", "interface/web/a.go", file("github.com/MemQL/OS/interface/web/app/build"), "imports github.com/MemQL/OS/interface/web/app/build:"},
		{"an app", "interface/web/a.go", file("github.com/MemQL/OS/campaigns"), "imports github.com/MemQL/OS/campaigns:"},
		{"the repository's root", "interface/web/a.go", file("github.com/MemQL/OS"), "imports github.com/MemQL/OS:"},
		{"a folder whose name only begins the same", "interface/web/a.go", file("github.com/MemQL/OS/interface/cached"), "imports github.com/MemQL/OS/interface/cached:"},
		{"a path written with an escape", "interface/web/a.go", file(`github.com/MemQL/\x4fS/interface/screen`), "imports github.com/MemQL/OS/interface/screen:"},
		{"a test", "interface/cache/a_test.go", file("github.com/MemQL/OS/interface/screen"), "interface/cache/a_test.go imports"},
		{"a file for the browser", "interface/web/a_js.go", file("github.com/MemQL/OS/interface/screen"), "interface/web/a_js.go imports"},
		{"a file below one of its folders", "interface/web/app/source.go", file("github.com/MemQL/OS/interface/screen"), ""},
		{"a file outside its folders", "interface/store/store.go", file("github.com/MemQL/OS/interface/screen"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := fstest.MapFS{
				"interface/cache/cache.go": file("context"),
				"interface/web/web.go":     file("github.com/MemQL/OS/interface/cache"),
				tc.path:                    tc.file,
			}
			problems, err := behaviourProblems(tree, folders)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if len(problems) != 0 {
					t.Fatalf("want no problem, got %q", problems)
				}
				return
			}
			if len(problems) != 1 || !strings.Contains(problems[0], tc.want) {
				t.Fatalf("want one problem holding %q, got %q", tc.want, problems)
			}
		})
	}
}

// TestTheBehaviourRuleCatchesEmbeddedFiles runs the check on files that
// embed a file of their own folder and on files that embed what lies below
// it, where the page is.
func TestTheBehaviourRuleCatchesEmbeddedFiles(t *testing.T) {
	file := func(line string) *fstest.MapFile {
		src := "package x\n\nimport \"embed\"\n\n// It has no //go:embed app line.\n" + line + "\nvar files embed.FS\n"
		return &fstest.MapFile{Data: []byte(src)}
	}
	for _, tc := range []struct {
		name string
		path string
		file *fstest.MapFile
		want string // a phrase the one problem must hold; "" means no problem
	}{
		{"a file of its own folder", "interface/web/a.go", file("//go:embed run.html"), ""},
		{"the page below it", "interface/web/a.go", file("//go:embed app"), "embeds app:"},
		{"the page with its hidden files", "interface/web/a.go", file("//go:embed all:app"), "embeds all:app:"},
		{"a file of the page", "interface/web/a.go", file("//go:embed app/page.html"), "embeds app/page.html:"},
		{"a name in quotes", "interface/web/a.go", file(`//go:embed "run.html"`), `embeds "run.html":`},
		{"a pattern", "interface/web/a.go", file("//go:embed *"), "embeds *:"},
		{"a pattern that is also a file's name", "interface/web/a.go", file("//go:embed [a]pp"), "embeds [a]pp:"},
		{"the second name on a line", "interface/web/a.go", file("//go:embed run.html app"), "embeds app:"},
		{"a test", "interface/web/a_test.go", file("//go:embed app"), "interface/web/a_test.go embeds"},
		{"a file below one of its folders", "interface/web/app/source.go", file("//go:embed src"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := fstest.MapFS{
				"interface/cache/cache.go":     {Data: []byte("package cache\n")},
				"interface/web/web.go":         {Data: []byte("package web\n")},
				"interface/web/run.html":       {},
				"interface/web/app/page.html":  {},
				"interface/web/app/src/app.ts": {},
				// Two files named as patterns that take in the page are
				// written: neither lets its pattern pass.
				"interface/web/[a]pp":   {},
				"interface/web/all:app": {},
				tc.path:                 tc.file,
			}
			problems, err := behaviourProblems(tree, []string{"interface/cache", "interface/web"})
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if len(problems) != 0 {
					t.Fatalf("want no problem, got %q", problems)
				}
				return
			}
			if len(problems) != 1 || !strings.Contains(problems[0], tc.want) {
				t.Fatalf("want one problem holding %q, got %q", tc.want, problems)
			}
		})
	}
}

// TestTheBehaviourRuleNeedsEveryFolder gives the check a folder that holds
// no Go file and a folder that is not there.
func TestTheBehaviourRuleNeedsEveryFolder(t *testing.T) {
	tree := fstest.MapFS{
		"interface/cache/cache.go": {Data: []byte("package cache\n")},
		"interface/web/notes.md":   {Data: []byte("import \"github.com/MemQL/OS/interface/screen\"\n")},
	}
	problems, err := behaviourProblems(tree, []string{"interface/cache", "interface/web", "interface/gone"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"interface/web holds no Go file", "interface/gone holds no Go file"}
	if len(problems) != len(want) {
		t.Fatalf("want %q, got %q", want, problems)
	}
	for i, phrase := range want {
		if !strings.HasPrefix(problems[i], phrase) {
			t.Errorf("want a problem beginning %q, got %q", phrase, problems[i])
		}
	}
}

// behaviourProblems reads every Go file directly in folders and returns each
// import of a package of this repository that is not one of them, each
// embedded name that is not the bare name of a file of the folder itself,
// and each folder that holds no Go file.
func behaviourProblems(root fs.FS, folders []string) ([]string, error) {
	var problems []string
	for _, dir := range folders {
		entries, err := fs.ReadDir(root, dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		files := 0
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			path := dir + "/" + entry.Name()
			src, err := fs.ReadFile(root, path)
			if err != nil {
				return nil, err
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), path, src, parser.ImportsOnly)
			if err != nil {
				return nil, err
			}
			files++
			for _, spec := range parsed.Imports {
				imported, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return nil, fmt.Errorf("%s: import %s: %w", path, spec.Path.Value, err)
				}
				if outsideBehaviour(imported, folders) {
					problems = append(problems, fmt.Sprintf("%s imports %s: the interface's behaviour packages are built from nothing else in this repository", path, imported))
				}
			}
			for _, name := range embedded(src) {
				// Only the bare name of a file of the folder itself passes.
				// A folder, a pattern, a quoted name or a path into a folder
				// below could take in the page, so each is a problem
				// whatever it names today.
				info, err := fs.Stat(root, dir+"/"+name)
				if strings.ContainsAny(name, "\"`*?[\\:/") || err != nil || info.IsDir() {
					problems = append(problems, fmt.Sprintf("%s embeds %s: the interface's behaviour packages embed only a file of their own folder", path, name))
				}
			}
		}
		if files == 0 {
			problems = append(problems, fmt.Sprintf("%s holds no Go file: the rule has nothing to keep there", dir))
		}
	}
	return problems, nil
}

// embedded returns each word the //go:embed lines of a Go file give, as it
// is written. Such a line begins with the directive, as the Go tool reads
// it. It reads lines, not Go, so a line of a raw string that looks like the
// directive is read as one: that can only report too much.
func embedded(src []byte) []string {
	var names []string
	for _, line := range strings.Split(string(src), "\n") {
		rest, directive := strings.CutPrefix(strings.TrimSpace(line), "//go:embed")
		if !directive || rest == "" || rest[0] != ' ' && rest[0] != '\t' {
			continue
		}
		names = append(names, strings.Fields(rest)...)
	}
	return names
}

// outsideBehaviour reports whether the import path is a package of this
// repository whose folder is not one of folders.
func outsideBehaviour(path string, folders []string) bool {
	if path == thisRepository {
		return true
	}
	folder, ours := strings.CutPrefix(path, thisRepository+"/")
	return ours && !slices.Contains(folders, folder)
}
