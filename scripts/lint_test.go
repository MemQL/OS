// lint_test.go -- the lint check can still fail.
//
// make test runs lint.sh on this repository, and its normal answer is "clean".
// A check that had stopped checking would answer the same, so this runs it,
// with the linter make built, on trees that must fail and on trees that must
// pass.
package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheLintCheckCatchesWhatItIsFor(t *testing.T) {
	linter := os.Getenv("MEMQL_LINTER")
	if linter == "" {
		t.Fatal("MEMQL_LINTER is unset: run `make test`, which builds today's linter and names it here")
	}
	const toml = "memql = \"1.0\"\nedition = \"2026\"\n"
	const note = "@belongsTo(cluster)\nconcept note {\n  title string\n  keeperId string\n}\n"
	// A copy of one of the engine's own queries, under a name given here.
	copyOf := func(name string) string {
		return "use accounts.concepts.{ account }\nuse accounts.shapes.{ clientAccountFull }\n\n" +
			"@unbounded(\"one row by its id\")\n@actor\nquery account " + name + " {\n  args {\n    accountId  string!\n  }\n" +
			"  filter  row => row.id == args.accountId\n  shape   clientAccountFull\n}\n"
	}
	for _, tc := range []struct {
		name  string
		files map[string]string
		fails string // the reason the check must give; "" means it must pass
		shows string // a line the output must hold
	}{
		{"a clean domain",
			map[string]string{"app/memql.toml": toml, "app/concepts.memql": note},
			"", "OK: 1 file(s) loaded"},
		{"no DSL yet",
			map[string]string{"interface/x.go": "package x\n"},
			"", "nothing to lint"},
		{"a domain the second tier leaves out is named",
			map[string]string{"platform/memql.toml": toml, "platform/concepts.memql": note},
			"", "Skipped: platform"},
		// Today's pipelines domain goes with the Pipelines app here, so the
		// linter's copy drops it, and an app folder of that name is checked
		// in both tiers: here another app's relationship can name its concept.
		{"an app folder named like the dropped pipelines domain",
			map[string]string{"pipelines/memql.toml": toml, "pipelines/concepts.memql": "@belongsTo(cluster)\nconcept token {\n  label string\n}\n",
				"app/memql.toml": toml, "app/concepts.memql": "use pipelines.concepts.{ token }\n\n@belongsTo(cluster)\nconcept note {\n  tokenId string\n\n" +
					"  @relationship(type=\"references\", field=\"tokenId\", target=token, direction=\"outgoing\")\n}\n"},
			"", "OK: 2 file(s) loaded"},
		// The engine's work domain is one its other domains lean on, so the
		// copy keeps it under another name and the Work app's folder is
		// checked in both tiers.
		{"an app folder named work, a name the engine's copy gives up",
			map[string]string{"work/memql.toml": toml, "work/concepts.memql": "@belongsTo(cluster)\nconcept token {\n  label string\n}\n",
				"app/memql.toml": toml, "app/concepts.memql": "use work.concepts.{ token }\n\n@belongsTo(cluster)\nconcept note {\n  tokenId string\n\n" +
					"  @relationship(type=\"references\", field=\"tokenId\", target=token, direction=\"outgoing\")\n}\n"},
			"", "OK: 2 file(s) loaded"},
		{"an unknown type",
			map[string]string{"app/memql.toml": toml, "app/concepts.memql": "@belongsTo(cluster)\nconcept note {\n  title nosuchtype\n}\n"},
			"the linter found errors", `unknown type "nosuchtype"`},
		{"an import of a concept that does not exist",
			map[string]string{"app/memql.toml": toml, "app/concepts.memql": note,
				"app/queries.memql": "use app.concepts.{ nosuchconcept }\n"},
			"the linter found errors", "nosuchconcept"},
		// The new engine has a key that today's has not. The linter reads a copy
		// without it, and refuses any other that it does not know.
		{"a rule with the key that only the new engine has",
			map[string]string{"app/memql.toml": toml, "app/concepts.memql": strings.Replace(note, "concept", "@serverWritten\n@rowAuthz(owner=\"keeperId\", gatedQueries)\nconcept", 1) + "// gatedQueries\n"},
			"", "OK: 1 file(s) loaded"},
		{"a rule with a key that neither has",
			map[string]string{"app/memql.toml": toml, "app/concepts.memql": strings.Replace(note, "concept", "@serverWritten\n@rowAuthz(owner=\"keeperId\", nosuchkey)\nconcept", 1)},
			"the linter found errors", "nosuchkey"},
		{"no language line",
			map[string]string{"app/concepts.memql": note},
			"the linter found errors", "declares no language line"},
		{"a warning",
			map[string]string{"app/memql.toml": toml, "app/concepts.memql": "concept note {\n  title string\n}\n"},
			"the linter warned", "declares no @belongsTo"},
		// The two cases below differ only in the query's name: what moved.txt
		// lists is the only engine name an app here may reuse.
		{"a copy of an engine query under a name of its own",
			map[string]string{"app/memql.toml": toml, "app/queries.memql": copyOf("clientAccountByIdHere")},
			"", "OK: 1 file(s) loaded"},
		{"a copy of an engine query under the engine's name, not on the moved list",
			map[string]string{"app/memql.toml": toml, "app/queries.memql": copyOf("clientAccountById")},
			"the linter found errors", `"clientAccountById"`},
		{"DSL the linter does not read",
			map[string]string{"_off/memql.toml": toml, "_off/concepts.memql": note},
			"the linter checked no file", "OK: 0 file(s)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for name, body := range tc.files {
				path := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			out, err := exec.Command("bash", "lint.sh", "run", linter, root).CombinedOutput()
			switch {
			case tc.fails == "" && err != nil:
				t.Fatalf("want a pass, got %v:\n%s", err, out)
			case tc.fails != "" && err == nil:
				t.Fatalf("want a failure (%s), got a pass:\n%s", tc.fails, out)
			case tc.fails != "" && !strings.Contains(string(out), tc.fails):
				t.Fatalf("want the failure to say %q:\n%s", tc.fails, out)
			}
			if !strings.Contains(string(out), tc.shows) {
				t.Fatalf("want the output to show %q:\n%s", tc.shows, out)
			}
		})
	}
}
