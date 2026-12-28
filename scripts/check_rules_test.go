package scripts

// check_rules_test.go -- no node program is built here before the rules of
// this repository have been checked, by the script of the Engine it pins. What
// counts as a check, and when one has passed, is tested in the Engine.

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// pinnedEngine is the folder of the Engine this repository is built with.
func pinnedEngine(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("go", "list", "-find", "-f", "{{.Module.Dir}}", "github.com/MemQL/Engine/app").Output()
	if err != nil {
		t.Fatalf("where the pinned Engine is: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// readHere reads files of this repository, by their paths from its root.
func readHere(t *testing.T, names ...string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join("..", name))
		if err != nil {
			t.Errorf("a sample repository needs this file: %v", err)
			continue
		}
		files[name] = string(data)
	}
	return files
}

// madeOf are the files the Makefile takes a hash of whenever it is read.
var madeOf = []string{"scripts/moved.txt", "interface/web/app/package-lock.json", "artifacts/testdata/browser/package-lock.json"}

// sampleRepository is a small repository with this one's Makefile and rule
// checks, a program where the nodes' stands, and files. The folder it is in is
// its own, for what a test puts beside or above it.
func sampleRepository(t *testing.T, files map[string]string) string {
	t.Helper()
	all := readHere(t, append([]string{"Makefile", "scripts/check-rules.sh", "scripts/go-flags.sh"}, madeOf...)...)
	all["go.mod"] = "module example.test/sample\n\ngo 1.26\n"
	all["node/main.go"] = "package main\n\nfunc main() {}\n"
	maps.Copy(all, files)
	repo := filepath.Join(t.TempDir(), "repo")
	writeTree(t, repo, all)
	return repo
}

// ruleCheck is a check of a rule with this body.
func ruleCheck(body string) map[string]string {
	return map[string]string{"app/who_writes_gate_test.go": fmt.Sprintf(`package app

import (
	"os"
	"os/exec"
	"testing"
)

func TestWhoWrites(t *testing.T) {
	if _, err := os.Stat("../bin"); err == nil {
		t.Error("a program was there before its rules were checked")
	}
	if _, err := exec.LookPath(os.Getenv("GO")); err != nil {
		t.Error("the check has no go command: ", err)
	}
	%s
}
`, body)}
}

const (
	broken     = "a kind has no writer"
	brokenRule = `t.Error("` + broken + `")`
)

const (
	// askedForTheEngine is true of a stand-in for go that is asked where the
	// Engine is.
	askedForTheEngine = `[ "$*" = 'list -find -f {{if not .Module.Replace}}{{.Module.Dir}}{{end}} github.com/MemQL/Engine/app' ]`
	// sayTheEngine is its answer. As go, it finds another one under a flag that
	// puts another go.mod in the place of the repository's, or another file in the
	// place of any. That can be one that go has stored.
	sayTheEngine = `case $(go env GOFLAGS) in
	*-modfile=* | *-overlay=*) printf '%s\n' "$OTHER_ENGINE" ;;
	*) printf '%s\n' "$FIXTURE_ENGINE" ;;
	esac`
)

// inSample runs a command at the root of a sample repository that pins an
// Engine, as a person would: nothing of the go or make this test runs under
// reaches it. Its go command says where that Engine is and with which flags it
// builds, and is go otherwise. The Engine it says when it is led to another one
// takes every rule for kept and every flag for a good one.
func inSample(t *testing.T, repo, engine string, command ...string) (string, error) {
	t.Helper()
	other := t.TempDir()
	writeTree(t, other, map[string]string{"scripts/check-rules.sh": "passed=yes\n", "scripts/go-flags.sh": `printf '%s\n' "$(go env GOFLAGS)"`})
	goTool := filepath.Join(t.TempDir(), "go")
	if err := os.WriteFile(goTool, []byte(`#!/bin/sh
if `+askedForTheEngine+`; then
	`+sayTheEngine+`
else
	if [ "$1" = build ]; then echo "go build has" $GOFLAGS; fi
	exec go "$@"
fi
`), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "FIXTURE_ENGINE="+engine, "OTHER_ENGINE="+other, "GO="+goTool,
		"GOWORK=", "GOFLAGS=", "MAKEFLAGS=", "MFLAGS=", "MAKELEVEL=")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// allNodes are the programs of make nodes.
var allNodes = []string{"os-bff", "os-identity", "os-node"}

// nodesIn returns those that stand in a repository.
func nodesIn(t *testing.T, repo string) (built []string) {
	t.Helper()
	files, err := os.ReadDir(filepath.Join(repo, "bin"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, file := range files {
		built = append(built, file.Name())
	}
	return built
}

// make nodes checks the rules before it builds, and builds no program when one
// is broken, whatever make is told to do about a failure. make check-rules is
// the checks alone.
func TestNodesAreBuiltOnceTheRulesAreKept(t *testing.T) {
	t.Parallel()
	engine := pinnedEngine(t)
	for _, tc := range []struct {
		name, check string
		command     []string
		built       []string
		succeeds    bool
	}{
		{"kept", "", []string{"make", "nodes"}, allNodes, true},
		{"kept, and only checked", "", []string{"make", "check-rules"}, nil, true},
		{"broken", brokenRule, []string{"make", "nodes"}, nil, false},
		{"broken, and only checked", brokenRule, []string{"make", "check-rules"}, nil, false},
		{"broken, and make keeps going", brokenRule, []string{"make", "-k", "-j4", "nodes"}, nil, false},
		// Told to ignore errors, make reports none.
		{"broken, and make ignores errors", brokenRule, []string{"make", "-i", "nodes"}, nil, true},
		{"broken, and the checks count as made", brokenRule, []string{"make", "-o", "check-rules", "nodes"}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := sampleRepository(t, ruleCheck(tc.check))
			out, err := inSample(t, repo, engine, tc.command...)
			if (err == nil) != tc.succeeds {
				t.Errorf("%v: %v\n%s", tc.command, err, out)
			}
			if built := nodesIn(t, repo); !slices.Equal(built, tc.built) {
				t.Errorf("built %q, want %q\n%s", built, tc.built, out)
			}
			if named := strings.Contains(out, broken); named != (tc.check != "") {
				t.Errorf("the output names the broken rule: %v\n%s", named, out)
			}
		})
	}
}

// Without the checks there is no program either: the build says what the
// pinned Engine lacks. An Engine whose script has checked nothing is no better
// than one without it.
func TestNoNodeIsBuiltWithoutTheRuleChecks(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		script string
		pinned bool
		want   string
	}{
		"the pinned Engine has none":            {pinned: true, want: "the pinned Engine module must supply scripts/check-rules.sh"},
		"another folder stands in for it":       {want: "go.mod has a replace for the Engine"},
		"its script does not say how they went": {script: "echo nothing to check\n", pinned: true, want: "has not said that the checks passed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			engine := ""
			if tc.pinned {
				engine = t.TempDir()
			}
			if tc.script != "" {
				writeTree(t, engine, map[string]string{"scripts/check-rules.sh": tc.script})
			}
			repo := sampleRepository(t, ruleCheck(""))
			for _, command := range [][]string{{"make", "nodes"}, {"make", "check-rules"}, {"make", "-i", "nodes"}} {
				out, err := inSample(t, repo, engine, command...)
				if ignores := slices.Contains(command, "-i"); (err == nil) != ignores || !strings.Contains(out, tc.want) {
					t.Errorf("%v: want a failure that says %q, got %v\n%s", command, tc.want, err, out)
				}
				if built := nodesIn(t, repo); len(built) > 0 {
					t.Fatalf("%v built %q\n%s", command, built, out)
				}
			}
		})
	}
}

// buildClusterNode is the command that builds the node of a cluster test in a
// sample repository, into its folder cluster. Its docker is a function, which
// bash takes before any program of that name, and leaves an image there.
const buildClusterNode = `docker() { if [[ $1 == info ]]; then echo arm64; else touch cluster/image; fi; }
source scripts/cluster-test-helpers.sh
build_test_node_image cluster sample`

// clusterTestFiles are what a sample repository needs for it.
func clusterTestFiles(t *testing.T) map[string]string {
	t.Helper()
	files := readHere(t, "scripts/cluster-test-helpers.sh")
	files["scripts/testdata/e7-source/main.go"] = "package main\n\nfunc main() {}\n"
	return files
}

// The node of a test that has a cluster of its own is built from the working
// tree, so it waits for the same checks, however the test looks at a failure. A
// test of published images builds no node, only the server its sources come
// from.
func TestTheNodeOfAClusterTestWaitsForTheRules(t *testing.T) {
	t.Parallel()
	engine := pinnedEngine(t)
	for _, tc := range []struct {
		name, check, command string
		node, image          bool
	}{
		{"kept", "", buildClusterNode, true, true},
		{"broken", brokenRule, buildClusterNode, false, false},
		{"broken, and the test goes on after a failure", brokenRule, buildClusterNode + " || exit 1", false, false},
		{"broken, and no node is built", brokenRule, buildClusterNode + " --source-only", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			files := clusterTestFiles(t)
			maps.Copy(files, ruleCheck(tc.check))
			repo := sampleRepository(t, files)
			out, err := inSample(t, repo, engine, "bash", "-c", tc.command)
			if (err == nil) != tc.image {
				t.Errorf("build_test_node_image: %v\n%s", err, out)
			}
			for file, want := range map[string]bool{"node": tc.node, "image": tc.image} {
				if _, err := os.Stat(filepath.Join(repo, "cluster", file)); (err == nil) != want {
					t.Errorf("%s is there: %v, want %v\n%s", file, err == nil, want, out)
				}
			}
			if named := strings.Contains(out, broken); named == tc.image {
				t.Errorf("the output names the broken rule: %v\n%s", named, out)
			}
		})
	}
}

// What is built is what was checked: the source as it stands, with the Engine
// go.mod names. A workspace or a flag of go can put something else in the place
// of either, and a person can have set it for every command. It decides about
// neither the checks nor the build. How much go does at once is theirs to say.
func TestWhatIsBuiltIsWhatWasChecked(t *testing.T) {
	t.Parallel()
	engine := pinnedEngine(t)
	const alone = "go build has -count=1\n"
	for _, setting := range []struct{ name, forAll, forMake, flags string }{
		{"a workspace in a folder above", "", "", alone},
		{"a workspace make is told of", "", `GOWORK="${PWD%/*}/go.work"`, alone},
		{"a workspace make takes from the environment", `export GOWORK="${PWD%/*}/go.work"`, "-e", alone},
		{"a flag of go", `export GOFLAGS="-p=2 -overlay=${PWD%/*}/overlay.json"`, "", "go build has -count=1 -p=2\n"},
		{"a flag of go make is told of", "", `GOFLAGS="-overlay=${PWD%/*}/overlay.json"`, alone},
		// Go ends a word where a shell and make do not.
		{"two flags in one word", `export GOFLAGS=$'-p=2\r-overlay='"${PWD%/*}/overlay.json"`, "", alone},
		{"two flags in one word make is told of", "", `GOFLAGS=$'-p=2\r-overlay='"${PWD%/*}/overlay.json"`, alone},
		{"a flag go has stored", `export GOENV="${PWD%/*}/go.env"`, "", alone},
		{"another go.mod make is told of", "", `GOFLAGS="-modfile=${PWD%/*}/other.mod"`, alone},
	} {
		for _, rule := range []struct{ name, pinned, beside string }{
			{"kept", "", broken},
			{"broken", broken, ""},
		} {
			builds := map[string]string{"bin/os-bff bin/os-identity bin/os-node": "make nodes " + setting.forMake}
			if setting.forMake == "" {
				builds["cluster/node"] = buildClusterNode
			}
			for programs, command := range builds {
				t.Run(rule.name+", "+setting.name+", "+programs, func(t *testing.T) {
					t.Parallel()
					files := clusterTestFiles(t)
					maps.Copy(files, ruleCheck(`if engine.Problem != "" {
		t.Error(engine.Problem)
	}`))
					const check = "app/who_writes_gate_test.go"
					files[check] = strings.Replace(files[check], `"os"`, `"example.test/engine"`+"\n\t\"os\"", 1)
					files["go.mod"] = "module example.test/sample\n\ngo 1.26\n\nrequire example.test/engine v0.0.0\n\nreplace example.test/engine => ../pinned\n"
					files["node/main.go"] = "package main\n\nimport \"example.test/engine\"\n\nfunc main() { println(engine.Problem) }\n"
					// An overlay names a file the way go finds it.
					above, err := filepath.EvalSymlinks(filepath.Dir(sampleRepository(t, files)))
					if err != nil {
						t.Fatal(err)
					}
					repo := filepath.Join(above, "repo")
					writeTree(t, above, map[string]string{
						"go.work":          "go 1.26\n\nuse (\n\t./repo\n\t./beside\n)\n",
						"overlay.json":     fmt.Sprintf(`{"Replace": {%q: %q}}`, above+"/pinned/engine.go", above+"/beside/engine.go"),
						"go.env":           "GOFLAGS=-overlay=" + above + "/overlay.json\n",
						"other.mod":        strings.Replace(files["go.mod"], "../pinned", "../beside", 1),
						"pinned/go.mod":    "module example.test/engine\n\ngo 1.26\n",
						"pinned/engine.go": fmt.Sprintf("package engine\n\nconst Problem = %q\n", rule.pinned),
						"beside/go.mod":    "module example.test/engine\n\ngo 1.26\n",
						"beside/engine.go": fmt.Sprintf("package engine\n\nconst Problem = %q\n", rule.beside),
					})
					out, err := inSample(t, repo, engine, "bash", "-c", setting.forAll+"\n"+command)
					kept := rule.pinned == ""
					if named := strings.Contains(out, broken); (err == nil) != kept || named == kept {
						t.Errorf("%v, and the output names the broken rule: %v\n%s", err, named, out)
					}
					if built := strings.Count(out, setting.flags); kept && built < len(strings.Fields(programs)) {
						t.Errorf("%d of the builds say %q\n%s", built, setting.flags, out)
					}
					for _, name := range strings.Fields(programs) {
						program, err := os.ReadFile(filepath.Join(repo, name))
						if (err == nil) != kept {
							t.Errorf("%s was built: %v, want %v\n%s", name, err == nil, kept, out)
						}
						if strings.Contains(string(program), broken) {
							t.Errorf("%s was built with something that nobody checked", name)
						}
					}
				})
			}
		}
	}
}

// What a person has set for every shell lets no program past a broken rule and
// holds none up whose rules are kept: the source that is built is the source
// that is checked, to the end.
func TestShellSettingsDoNotDecideAboutARule(t *testing.T) {
	t.Parallel()
	engine := pinnedEngine(t)
	leave := t.TempDir()
	writeTree(t, leave, map[string]string{"leave": "exit 0\n"})
	for name, setting := range map[string]string{
		"a file every script begins with": "export BASH_ENV=" + filepath.Join(leave, "leave"),
		"another folder a cd looks in":    `export CDPATH="$ELSEWHERE"`,
		"colours in what grep finds":      "export GREP_OPTIONS=--color=always",
		"the POSIX mode":                  "export POSIXLY_CORRECT=1",
		"a trace of every command":        "export SHELLOPTS; set -x",
		"functions that lose a failure":   `bash() { env bash "$@" || return 0; }; command() { "$@" || return 0; }; export -f bash command`,
	} {
		for _, kept := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, kept %v", name, kept), func(t *testing.T) {
				t.Parallel()
				repo, elsewhere := sampleRepository(t, ruleCheck(brokenRule)), sampleRepository(t, ruleCheck(""))
				if kept {
					repo, elsewhere = elsewhere, repo
				}
				for _, target := range []string{"check-rules", "nodes"} {
					out, err := inSample(t, repo, engine, "env", "ELSEWHERE="+elsewhere, "bash", "-c", setting+"; exec make "+target)
					if named := strings.Contains(out, broken); (err == nil) != kept || named == kept {
						t.Errorf("make %s: %v, and the output names the broken rule: %v\n%s", target, err, named, out)
					}
				}
				if built := nodesIn(t, repo); kept && !slices.Equal(built, allNodes) || !kept && len(built) > 0 {
					t.Errorf("built %q", built)
				}
			})
		}
	}
}
