package main

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MemQL/Engine/component/auth"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// repository is the root of this repository.
const repository = ".."

// appsFromElsewhere is each app of this program that has none of its definitions
// in the repository at root. A definition is known by its text: wherever it
// stands there, and under whatever name it is registered, its app is one of that
// repository.
//
// An instance can have a program of its own: this package, linked with an app of
// another repository. The tests here run on that program too. What they compare
// with a list or a review that is kept here is about the apps of this
// repository. The loader holds every app to the rules when a node starts, and
// readWithoutAnApp asks every app for the one that the loader does not hold.
func appsFromElsewhere(t *testing.T, root string) map[string]bool {
	t.Helper()
	var here []string
	for _, text := range definitions(t, os.DirFS(root)) {
		here = append(here, text)
	}
	apps := map[string]bool{}
	for app, texts := range definitionsOfTheApps(t) {
		if !slices.ContainsFunc(texts, func(text string) bool { return slices.Contains(here, text) }) {
			apps[app] = true
		}
	}
	return apps
}

// The linter reads each definition here as one of the app that the folder at the
// root is named for, and the tests of this package read the apps of the program
// they run in. A definition of another app, or of one that only another program
// has, would be checked as something it is not, or by nobody.
func TestAnAppGoesByTheNameOfItsFolder(t *testing.T) {
	for _, problem := range notInTheProgram(t, repository) {
		t.Error(problem)
	}
}

// notInTheProgram is each definition in the repository at root that this program
// does not have in the app its folder is named for.
func notInTheProgram(t *testing.T, root string) (problems []string) {
	t.Helper()
	apps, here := definitionsOfTheApps(t), definitions(t, os.DirFS(root))
	if len(here) == 0 {
		return []string{"no definition stands here"}
	}
	for file, text := range here {
		if app, _, _ := strings.Cut(file, "/"); !slices.Contains(apps[app], text) {
			problems = append(problems, file+": no app "+app+" of this program has this definition. An app stands in the folder of its name, and every program has it.")
		}
	}
	slices.Sort(problems)
	return problems
}

// definitionsOfTheApps are the texts of the .memql files of each app of this
// program.
func definitionsOfTheApps(t *testing.T) map[string][]string {
	t.Helper()
	tree, apps := dsl.Tree(), map[string][]string{}
	for file, text := range definitions(t, tree) {
		if app, _, _ := strings.Cut(file, "/"); dsl.SourceOf(tree, app) == dsl.SourcePack {
			apps[app] = append(apps[app], text)
		}
	}
	return apps
}

// definitions are the texts of the .memql files in a tree by their paths. What
// begins with a dot, like a folder .cache, is no part of a repository. The
// Engine reads no file below a folder like _letters, but such a folder can
// itself be an app's.
func definitions(t *testing.T, tree fs.FS) map[string]string {
	t.Helper()
	texts := map[string]string{}
	if err := fs.WalkDir(tree, ".", func(file string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() && file != "." && strings.HasPrefix(entry.Name(), "."):
			return fs.SkipDir
		case entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || path.Ext(file) != ".memql":
			return nil
		}
		text, err := fs.ReadFile(tree, file)
		texts[file] = string(text)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return texts
}

// The app here is made up, and registered as the init of an app's package
// registers it. It is judged by the tests of the repository it stands in,
// wherever it stands there, and by no other's. Where it stands in another place
// than the folder of its name, that is told as well.
func TestAnAppIsJudgedWhereItsDefinitionsStand(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "madeup")
	if err := os.CopyFS(folder, fstest.MapFS{
		"memql.toml": {Data: []byte("memql = \"1.0\"\nedition = \"2026\"\n")},
		"concepts.memql": {Data: []byte("@rowAuthz(owner=\"writtenBy\")\n@belongsTo(cluster)\nconcept page {\n  text string!\n  writtenBy string! @serverSet\n}\n" +
			"@rowAuthz(owner=\"writtenBy\", account=\"accountId\")\n@belongsTo(account, stated)\nconcept letter {\n  text string!\n  writtenBy string! @serverSet\n  accountId string\n}\n")},
		"logic.memql":     {Data: []byte("logic madeupCount {\n  return 1\n}\n")},
		"mutations.memql": {Data: []byte("@actor\nmutation page madeupWrite {\n  args {\n    pageId string!\n    text string!\n  }\n  insert {\n    accept { text }\n    stamp {\n      id: args.pageId\n      writtenBy: actor.userId\n    }\n  }\n}\n")},
	}); err != nil {
		t.Fatal(err)
	}
	dsl.RegisterTree("madeup", os.DirFS(folder))
	before := nodes.All()
	t.Cleanup(func() {
		dsl.UnregisterTree("madeup")
		nodes.ReplaceAll(before)
	})
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "")
	report, err := discovery.Read(discoverytest.CallIn(auth.RoleOwner, "self", nil), engine, "appDiscoveryGaps", nil)
	if err != nil {
		t.Fatal(err)
	}
	// As it is told of an app that has registered in the catalogue as well, and of
	// Identity, which is the Engine's and has its review here.
	for _, app := range []string{"identity", "madeup"} {
		report.Gaps = append(report.Gaps, discovery.Gap{Domain: app, Operation: "madeupKeep", Reason: "unreviewed task", Audience: "developer", Via: "review required"})
	}
	// The loader leaves this kind out, and no node with it starts.
	if err := os.WriteFile(filepath.Join(folder, "loose.memql"), []byte("@belongsTo(cluster)\nconcept loose {\n  text string!\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ofIdentity := "madeupKeep of identity has no place in the catalogue: unreviewed task"
	ofNoApp := `v1:madeup:letter is read by an account's members and registered for no app. Where the app madeup registers its tree, add memql.RegisterOrganizationOwned("v1:madeup:letter", "app:madeup")`
	itsOwn := []string{
		"madeup/loose.memql: ",
		ofNoApp,
		`v1:madeup:letter says @rowAuthz(owner="writtenBy", account="accountId") @belongsTo(account, stated) and is not in rowRules.`,
		`v1:madeup:page says @rowAuthz(owner="writtenBy") @belongsTo(cluster) and is not in rowRules.`,
		"v1:madeup:page madeupWrite says insert writtenBy: actor.userId and is not in clientWrites.",
		"madeup madeupCount states no gate and is not in clientCalls.",
		ofIdentity,
		"madeupKeep of madeup has no place in the catalogue: unreviewed task",
		"madeupCount of madeup has no place in the catalogue: its app is not in it",
		"madeupWrite of madeup has no place in the catalogue: its app is not in it",
	}
	check := func(t *testing.T, root string, want []string) {
		t.Helper()
		var said []string
		elsewhere := appsFromElsewhere(t, root)
		for _, problem := range slices.Concat(
			kindsOtherwiseThanListed(t, elsewhere),
			otherwiseThanListed("clientWrites", clientWritesOf(t, engine, elsewhere), clientWrites),
			callsOtherwiseThanListed(clientCallsOf(engine.Functions().Snapshot(), elsewhere), clientCalls),
			withoutAPlace(report, engine.Functions().Snapshot(), elsewhere)) {
			// Anything else is told by the test of its own.
			if strings.Contains(problem, "madeup") {
				said = append(said, problem)
			}
		}
		if !slices.EqualFunc(said, want, strings.HasPrefix) {
			t.Errorf("it is said that %q, want %q", said, want)
		}
	}
	t.Run("in another repository", func(t *testing.T) { check(t, repository, []string{ofNoApp, ofIdentity}) })
	t.Run("in another repository, with an app for each kind", func(t *testing.T) {
		memql.RegisterOrganizationOwned("v1:madeup:letter", "app:madeup")
		t.Cleanup(func() { memql.UnregisterOrganizationOwned("v1:madeup:letter") })
		check(t, repository, []string{ofIdentity})
	})
	for _, c := range []struct {
		place          string
		said, notThere []string
	}{
		{"madeup", itsOwn, nil},
		{"letters", itsOwn, []string{"letters/concepts.memql: no app letters ", "letters/logic.memql: no app letters ", "letters/loose.memql: no app letters ", "letters/mutations.memql: no app letters "}},
		{"work/letters", itsOwn, []string{"work/letters/concepts.memql: no app work ", "work/letters/logic.memql: no app work ", "work/letters/loose.memql: no app work ", "work/letters/mutations.memql: no app work "}},
		{"work/_letters", itsOwn, []string{"work/_letters/concepts.memql: no app work ", "work/_letters/logic.memql: no app work ", "work/_letters/loose.memql: no app work ", "work/_letters/mutations.memql: no app work "}},
		{".cache/madeup", []string{ofNoApp, ofIdentity}, []string{"no definition stands here"}},
	} {
		t.Run("in its own as "+c.place, func(t *testing.T) {
			root := t.TempDir()
			if err := os.CopyFS(filepath.Join(root, filepath.FromSlash(c.place)), os.DirFS(folder)); err != nil {
				t.Fatal(err)
			}
			check(t, root, c.said)
			if said := notInTheProgram(t, root); !slices.EqualFunc(said, c.notThere, strings.HasPrefix) {
				t.Errorf("about its place it is said that %q, want %q", said, c.notThere)
			}
		})
	}
}
