package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// OS selects the app-linked entry point and feature tags for each role.
// Engine owns the shared build, labeling, and registry digest checks. No flag of
// go that a person has set puts the recipe of another one in its place.
func TestOSImagesUsePinnedEngineRecipe(t *testing.T) {
	goTool := filepath.Join(t.TempDir(), "go")
	if err := os.WriteFile(goTool, []byte("#!/bin/sh\n"+askedForTheEngine+" || exit 1\n"+sayTheEngine+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	// Where the recipe has put the commit whose tests have passed, MemQL Cockpit is
	// built before any node.
	source := t.TempDir()
	writeTree(t, source, map[string]string{"scripts/build-cockpit.sh": `echo "cockpit $GOWORK $GOFLAGS"` + "\n"})
	system := t.TempDir()
	if err := os.WriteFile(filepath.Join(system, "uname"), []byte("#!/bin/sh\necho $SYSTEM\n"), 0755); err != nil {
		t.Fatal(err)
	}
	recipe := `image_release_init() { echo "$*"; image_source=` + source + ` image_go_work=work image_go_flags=flags; }
release_node() { echo "$*"; }
image_release_finish() { echo finish; }
`
	for name, script := range map[string]string{"FIXTURE_ENGINE": recipe, "OTHER_ENGINE": "echo another\n" + recipe} {
		engine := t.TempDir()
		writeTree(t, engine, map[string]string{"scripts/release-images.sh": script})
		t.Setenv(name, engine)
	}
	stored := t.TempDir()
	writeTree(t, stored, map[string]string{"go.env": "GOFLAGS=-modfile=/another/go.mod\n"})
	for _, setting := range []string{"GOFLAGS=", "GOFLAGS=-modfile=/another/go.mod", "GOFLAGS=-overlay=/another/overlay.json", "GOENV=" + stored + "/go.env"} {
		for _, tc := range []struct{ target, mode, system, cockpit string }{
			{"images", "build", "Darwin", "\ncockpit work flags"},
			{"images", "build", "Linux", "\nimages: these are without MemQL Cockpit, which is built on a Mac"},
			{"publish-images", "publish", "Darwin", ""},
		} {
			cmd := exec.Command("make", "-s", "-C", "..", tc.target, "GO="+goTool)
			cmd.Env = append(os.Environ(), "PATH="+system+":"+os.Getenv("PATH"), "SYSTEM="+tc.system, "GOFLAGS=", setting)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s with %s: %v: %s", tc.target, setting, err, out)
			}
			want := strings.Join([]string{"OS " + tc.mode + tc.cockpit, "identity ./node identity identity", "api ./node bff bff", "sites ./node - sites", "workbench ./node - workbench ./deploy/workbench-image/Dockerfile", "finish", ""}, "\n")
			if string(out) != want {
				t.Errorf("%s with %s selected the wrong node builds:\n%s", tc.target, setting, out)
			}
		}
	}
}

func TestImagesRequireReleasedEngine(t *testing.T) {
	goTool := filepath.Join(t.TempDir(), "go")
	if err := os.WriteFile(goTool, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("make", "-s", "-C", "..", "images", "GO="+goTool)
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "the pinned Engine module must supply its image recipe") {
		t.Fatalf("missing released recipe: %v: %s", err, out)
	}
}

// The tests of this repository decide about its images: they run on the commit
// first, no program is built when one fails, and each image says at which
// commit they passed. The recipe of the pinned Engine sees to that. Here the
// commit has tests that take no time, and go and docker are stand-ins that
// write down what they are asked for.
func TestImagesAreBuiltFromACommitWhoseTestsPass(t *testing.T) {
	t.Parallel()
	engine := pinnedEngine(t)
	for name, failure := range map[string]string{"they pass": "", "they fail": "a kind has no writer"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo, tools := t.TempDir(), t.TempDir()
			files := readHere(t, append([]string{"Makefile", "scripts/os-images.sh", "scripts/build-cockpit.sh"}, madeOf...)...)
			files["os.mk"] = files["Makefile"]
			files["Makefile"] = "test:\n\t@echo \"test $$(cat source)\" >> \"$$STEPS\"\n\t@test -z \"$$FAILURE\"\n"
			files["source"] = "committed"
			writeTree(t, repo, files)
			git := func(args ...string) string {
				all := append([]string{"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.test",
					"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)
				out, err := exec.Command("git", all...).CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v: %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			git("init", "-q")
			git("add", ".")
			git("commit", "-qm", "sample")
			commit := git("rev-parse", "HEAD")
			writeTree(t, repo, map[string]string{"source": "not committed"})

			for tool, script := range map[string]string{
				"go": `#!/bin/sh
case "$1" in
list) echo "$FIXTURE_ENGINE" ;;
build)
	for package; do
		[ "$before" != -o ] || { mkdir -p "${package%/*}" && echo program > "$package"; }
		before=$package
	done
	echo "go build $package $(cat source)" >> "$STEPS" ;;
esac
`,
				"uname": "#!/bin/sh\necho Darwin\n",
				"docker": `#!/bin/sh
said="docker $1"
for word in "$@"; do
	case "$word" in io.memql.image.role=*|io.memql.image.tested=*) said="$said ${word#io.memql.image.}" ;; esac
done
echo "$said" >> "$STEPS"
`,
			} {
				if err := os.WriteFile(filepath.Join(tools, tool), []byte(script), 0755); err != nil {
					t.Fatal(err)
				}
			}
			steps := filepath.Join(tools, "steps")
			cmd := exec.Command("make", "-f", "os.mk", "images")
			cmd.Dir = repo
			cmd.Env = append(os.Environ(), "PATH="+tools+":"+os.Getenv("PATH"), "GO=go", "FIXTURE_ENGINE="+engine, "STEPS="+steps, "FAILURE="+failure,
				"IMAGE_REGISTRY=localhost:5443/team", "IMAGE_PLATFORM=linux/arm64", "GOFLAGS=", "MAKEFLAGS=", "MFLAGS=", "MAKELEVEL=")
			out, err := cmd.CombinedOutput()
			if (err == nil) != (failure == "") {
				t.Errorf("make images: %v\n%s", err, out)
			}
			want := "test committed\n"
			if failure == "" {
				// For a Mac, for Windows and for Linux, each with two kinds of processor.
				want += strings.Repeat("go build ./cmd/memql-cockpit committed\n", 6)
				for _, role := range []string{"identity", "api", "sites", "workbench"} {
					want += "go build ./node committed\ndocker build role=" + role + " tested=" + commit + "\n"
				}
			}
			if took, _ := os.ReadFile(steps); string(took) != want {
				t.Errorf("make images took the steps\n%swant\n%s\n%s", took, want, out)
			}
		})
	}
}
