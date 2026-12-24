// moved_test.go -- what moved here from the engine is removed from the
// linter's copy of the engine, and nothing else is.
//
// Today's linter refuses an app here that declares a query or a mutation under
// a name today's engine still declares. So before it builds the linter,
// lint.sh deletes, in its own throwaway checkout of the engine, each
// declaration scripts/moved.txt lists. Three things keep that list from
// hiding a real mistake, and these tests hold them: the delete step removes
// exactly what a line names; a name the engine copy lacks stops the build; and
// a name no app here declares fails the check. A domain line drops one of the
// engine's domains whole, and stops the build when the copy lacks it. A pack
// line leaves one of the engine's packs a stub that registers nothing, and
// stops the build when the copy lacks the pack or the pack names another
// domain. A changed list builds a new linter, because the linter's file name
// carries the list's hash.
package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// writeTree writes files, named by slash paths, under root.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const queries = `use common.traits.{ isNotDeleted }

/// Stays.
query site siteKept {
  filter row => isNotDeleted(row)
}

/// Goes.
@description("goes")
@cache(
  ttl: 5
)
query site siteGone {
  args {
    id string @required
  }
  filter row => row.id == args.id
}

/// Stays: its name only starts like the one that goes.
query site siteGoneToo {
  filter row => isNotDeleted(row)
}
`

const embed = "package dsl\n\n//go:embed memql.toml all:pipelines all:platform\nvar embedFS embed.FS\n"

// pack is a pack of the engine as it declares its domain, and stub what a
// pack line leaves of it.
const (
	pack = "package wholesalepack\n\n// Domain is the DSL namespace this pack owns.\nconst Domain = \"wholesale\"\n\nfunc Register(domain string) {}\n"
	stub = "package wholesalepack\n\nconst Domain = \"wholesale\"\n\nfunc Register(string) {}\n"
)

const seeds = `// ---- app:x/deploy ----
@description("owner: deploy")
seed capability cap-owner-deploy { roleSlug: "owner"  verb: "execute"  resourceType: "app:x/deploy"  predefined: true }
@description("developer: deploy")
seed capability cap-developer-deploy { roleSlug: "developer"  verb: "execute"  resourceType: "app:x/deploy"  predefined: true }
`

func TestTheDeleteStepRemovesExactlyWhatIsListed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		moved string
		fails string            // what the failure must say; "" means it must pass
		want  map[string]string // the engine files after the step
		gone  string            // the paths the step must remove, space-separated
	}{
		{"a declaration goes with its doc comment and annotations",
			"dsl/platform/queries.memql query siteGone\n", "",
			map[string]string{"dsl/platform/queries.memql": strings.Replace(queries,
				"/// Goes.\n@description(\"goes\")\n@cache(\n  ttl: 5\n)\nquery site siteGone {\n  args {\n    id string @required\n  }\n  filter row => row.id == args.id\n}\n", "", 1)}, ""},
		{"a one-line seed row goes with its description",
			"# a comment, then a blank line\n\ndsl/rbac/seeds.memql seed cap-owner-deploy\n", "",
			map[string]string{"dsl/rbac/seeds.memql": strings.Replace(seeds,
				"@description(\"owner: deploy\")\nseed capability cap-owner-deploy { roleSlug: \"owner\"  verb: \"execute\"  resourceType: \"app:x/deploy\"  predefined: true }\n", "", 1)}, ""},
		{"a cut declaration goes the same way",
			"dsl/platform/queries.memql query siteGone cut\n", "",
			map[string]string{"dsl/platform/queries.memql": strings.Replace(queries,
				"/// Goes.\n@description(\"goes\")\n@cache(\n  ttl: 5\n)\nquery site siteGone {\n  args {\n    id string @required\n  }\n  filter row => row.id == args.id\n}\n", "", 1)}, ""},
		{"a list with nothing on it changes nothing",
			"# nothing has moved yet\n", "",
			map[string]string{"dsl/platform/queries.memql": queries, "dsl/rbac/seeds.memql": seeds}, ""},
		{"a domain goes whole, and out of the embed list",
			"dsl/pipelines domain pipelines\n", "",
			map[string]string{"dsl/embed.go": strings.Replace(embed, " all:pipelines", "", 1), "dsl/platform/queries.memql": queries},
			"dsl/pipelines"},
		{"a domain the engine copy lacks",
			"dsl/nowhere domain nowhere\n",
			"dsl/nowhere is not in the engine copy", nil, ""},
		{"a domain the embed list lacks",
			"dsl/rbac domain rbac\n",
			"rbac is not in the embed list of dsl/embed.go", nil, ""},
		{"cut on a line that names a domain",
			"dsl/pipelines domain pipelines cut\n",
			"line 1 of", nil, ""},
		{"a domain line whose path is not its domain",
			"dsl/platform domain pipelines\n",
			"want 'dsl/<name> domain <name>'", nil, ""},
		{"a name the engine copy lacks",
			"dsl/platform/queries.memql query siteNowhere\n",
			"query siteNowhere is not in dsl/platform/queries.memql", nil, ""},
		{"a file the engine copy lacks",
			"dsl/platform/nofile.memql query siteGone\n",
			"dsl/platform/nofile.memql is not in the engine copy", nil, ""},
		{"a line that is not a file, a kind and a name",
			"dsl/platform/queries.memql siteGone\n",
			"line 1 of", nil, ""},
		{"a fourth word that is not cut",
			"dsl/platform/queries.memql query siteGone kept\n",
			"line 1 of", nil, ""},
		{"a pack is left a stub that registers nothing",
			"packs/wholesalepack pack wholesale\n", "",
			map[string]string{"packs/wholesalepack/wholesalepack.go": stub, "dsl/embed.go": embed},
			"packs/wholesalepack/pack.go packs/wholesalepack/dsl"},
		{"a pack the engine copy lacks",
			"packs/nopack pack wholesale\n",
			"packs/nopack is not in the engine copy", nil, ""},
		{"a pack that names another domain",
			"packs/wholesalepack pack reviews\n",
			`packs/wholesalepack does not declare const Domain = "reviews"`, nil, ""},
		{"a pack line whose path is not a pack",
			"dsl/wholesale pack wholesale\n",
			"want 'packs/<dir> pack <name>'", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			engine, list := t.TempDir(), filepath.Join(t.TempDir(), "moved.txt")
			writeTree(t, engine, map[string]string{"dsl/platform/queries.memql": queries, "dsl/rbac/seeds.memql": seeds,
				"dsl/embed.go": embed, "dsl/pipelines/queries.memql": queries,
				"packs/wholesalepack/pack.go": pack, "packs/wholesalepack/dsl/concepts.memql": "concept application {\n  companyName string\n}\n"})
			writeTree(t, filepath.Dir(list), map[string]string{"moved.txt": tc.moved})
			out, err := exec.Command("bash", "lint.sh", "delete", engine, list).CombinedOutput()
			switch {
			case tc.fails == "" && err != nil:
				t.Fatalf("want a pass, got %v:\n%s", err, out)
			case tc.fails != "" && err == nil:
				t.Fatalf("want a failure (%s), got a pass:\n%s", tc.fails, out)
			case tc.fails != "" && !strings.Contains(string(out), tc.fails):
				t.Fatalf("want the failure to say %q:\n%s", tc.fails, out)
			}
			for name, want := range tc.want {
				got, err := os.ReadFile(filepath.Join(engine, filepath.FromSlash(name)))
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != want {
					t.Fatalf("%s after the step:\n%s\nwant:\n%s", name, got, want)
				}
			}
			for _, gone := range strings.Fields(tc.gone) {
				if _, err := os.Stat(filepath.Join(engine, filepath.FromSlash(gone))); !os.IsNotExist(err) {
					t.Fatalf("%s is still in the engine copy after the step (%v)", gone, err)
				}
			}
		})
	}
}

// A domain other domains of the engine lean on cannot go: an aside line keeps
// it under the name engine<name>, and turns their imports and ids to that, so
// the name is free for the app here.
func TestADomainMarkedAsideKeepsItsDeclarationsUnderAnotherName(t *testing.T) {
	const (
		concepts = "concept run {\n  title string\n}\n"
		leaning  = "use work.concepts.{ run }\nuse workbench.concepts.{ bench }\n\n// v1:work:run and v1:workbench:bench\n"
		turned   = "use enginework.concepts.{ run }\nuse workbench.concepts.{ bench }\n\n// v1:enginework:run and v1:workbench:bench\n"
		embedded = "package dsl\n\n//go:embed memql.toml all:work all:workbench\nvar embedFS embed.FS\n"
	)
	for _, tc := range []struct {
		name, moved, fails string
	}{
		{"the domain is kept aside", "dsl/work domain work aside\n", ""},
		{"a domain the engine copy lacks", "dsl/nowhere domain nowhere aside\n", "dsl/nowhere is not in the engine copy"},
		{"aside on a line that names no domain", "dsl/work/concepts.memql concept run aside\n", "line 1 of"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			engine, list := t.TempDir(), filepath.Join(t.TempDir(), "moved.txt")
			writeTree(t, engine, map[string]string{"dsl/embed.go": embedded, "dsl/work/concepts.memql": concepts,
				"dsl/work/queries.memql": leaning, "dsl/agents/concepts.memql": leaning, "packs/reviews/dsl/concepts.memql": leaning})
			writeTree(t, filepath.Dir(list), map[string]string{"moved.txt": tc.moved})
			out, err := exec.Command("bash", "lint.sh", "delete", engine, list).CombinedOutput()
			if tc.fails != "" {
				if err == nil || !strings.Contains(string(out), tc.fails) {
					t.Fatalf("want the failure to say %q, got %v:\n%s", tc.fails, err, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("want a pass, got %v:\n%s", err, out)
			}
			for name, want := range map[string]string{
				"dsl/embed.go":                     strings.Replace(embedded, "all:work ", "all:enginework ", 1),
				"dsl/enginework/concepts.memql":    concepts,
				"dsl/enginework/queries.memql":     turned,
				"dsl/agents/concepts.memql":        turned,
				"packs/reviews/dsl/concepts.memql": turned,
			} {
				got, err := os.ReadFile(filepath.Join(engine, filepath.FromSlash(name)))
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != want {
					t.Errorf("%s after the step:\n%s\nwant:\n%s", name, got, want)
				}
			}
			if _, err := os.Stat(filepath.Join(engine, "dsl", "work")); !os.IsNotExist(err) {
				t.Errorf("dsl/work is still in the engine copy after the step (%v)", err)
			}
		})
	}
}

func TestTheMovedListOnlyNamesWhatAnAppHereDeclares(t *testing.T) {
	linter := os.Getenv("MEMQL_LINTER")
	if linter == "" {
		t.Fatal("MEMQL_LINTER is unset: run `make test`, which builds today's linter and names it here")
	}
	app := map[string]string{
		"app/memql.toml":     "memql = \"1.0\"\nedition = \"2026\"\n",
		"app/concepts.memql": "@belongsTo(cluster)\nconcept note {\n  title string\n}\n",
	}
	for _, tc := range []struct {
		name  string
		moved string
		fails string
	}{
		{"a listed name an app here declares", "dsl/platform/concepts.memql concept note\n", ""},
		{"a list with nothing on it", "# nothing has moved yet\n", ""},
		{"a listed name no app here declares", "dsl/platform/queries.memql query siteById\n",
			"no app here declares query siteById"},
		// A cut line is the other way round: the engine copy loses the
		// declaration, and no app here takes it.
		{"a cut name no app here declares", "dsl/platform/queries.memql query siteById cut\n", ""},
		{"a cut name an app here declares", "dsl/platform/concepts.memql concept note cut\n",
			"an app here declares concept note"},
		// A domain line names one of the engine's domains, not a declaration:
		// it goes with an app here, which need not hold anything of it yet.
		{"a domain line", "dsl/pipelines domain pipelines\n", ""},
		// A pack line names one of the engine's packs, which is not a
		// declaration either.
		{"a pack line", "packs/wholesalepack pack wholesale\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root, list := t.TempDir(), filepath.Join(t.TempDir(), "moved.txt")
			writeTree(t, root, app)
			writeTree(t, filepath.Dir(list), map[string]string{"moved.txt": tc.moved})
			out, err := exec.Command("bash", "lint.sh", "run", linter, root, list).CombinedOutput()
			switch {
			case tc.fails == "" && err != nil:
				t.Fatalf("want a pass, got %v:\n%s", err, out)
			case tc.fails != "" && err == nil:
				t.Fatalf("want a failure (%s), got a pass:\n%s", tc.fails, out)
			case tc.fails != "" && !strings.Contains(string(out), tc.fails):
				t.Fatalf("want the failure to say %q:\n%s", tc.fails, out)
			}
		})
	}
}

func TestAChangedListBuildsANewLinter(t *testing.T) {
	linterFor := func(moved string) string {
		list := filepath.Join(t.TempDir(), "moved.txt")
		writeTree(t, filepath.Dir(list), map[string]string{"moved.txt": moved})
		out, err := exec.Command("make", "--no-print-directory", "-n", "-C", "..", "lint", "MOVED="+list).CombinedOutput()
		if err != nil {
			t.Fatalf("make -n lint: %v:\n%s", err, out)
		}
		name := regexp.MustCompile(`\.cache/memqllint-[0-9a-f]{40}-[0-9a-f]+`).FindString(string(out))
		if name == "" {
			t.Fatalf("no linter named by the list's hash in:\n%s", out)
		}
		return name
	}
	empty := linterFor("")
	moved := linterFor("dsl/platform/queries.memql query siteById\n")
	if empty == moved {
		t.Fatalf("a changed list kept the linter %s", empty)
	}
	if again := linterFor("dsl/platform/queries.memql query siteById\n"); again != moved {
		t.Fatalf("the same list named two linters: %s and %s", moved, again)
	}
}
