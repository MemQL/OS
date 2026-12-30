package main

// license_gate_test.go -- what becomes of each thing that runs without a person, or that somebody
// reaches who is not signed in, when the instance no longer has its app (auth.InstanceHas). Of
// people the Engine asks before their permissions. It can't ask here. So a new automation, form,
// read, page, wiring, route, component, program, listener or builtin without a right stops every
// build until it has a line.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables/shopper"
)

type fate string

const (
	isCore fate = "is of a core app, which every instance has"
	stops  fate = "stops, and nothing is deleted"
	closes fate = "says that it is closed"
	goesOn fate = "goes on"
	person fate = "a person asks for it, and is refused by the Engine or by its handler"
)

type line struct {
	app string
	is  fate
	why string // of one that goes on
}

const liveWebsite = "a live website stays as it is"

var withoutTheApp = map[string]line{
	"automation sweepEmailOperations":           {"email", isCore, ""},
	"automation sweepEmailJourneys":             {"campaigns", stops, ""},
	"automation pollPackageUpstreams":           {"pipelines", stops, ""},
	"automation notifyWholesaleTeam":            {"wholesale", stops, ""},
	"automation mailWholesaleApplicants":        {"wholesale", stops, ""},
	"automation syncWholesaleAccess":            {"wholesale", stops, ""},
	"automation reconcileCustomDomains":         {"deployables", goesOn, "a live address keeps its certificate"},
	"automation notePackageVersionOnSiteChange": {"deployables", goesOn, "it keeps a version in step and starts nothing"},

	"form campaigns/subscribe":   {"campaigns", closes, ""},
	"form reviews/review":        {"reviews", closes, ""},
	"form wholesale/application": {"wholesale", closes, ""},
	"form wholesale/acceptance":  {"wholesale", closes, ""},
	"read wholesale/terms":       {"wholesale", closes, ""},
	"read wholesale/priceSheet":  {"wholesale", closes, ""},
	"read reviews/draft":         {"reviews", closes, ""},
	"read reviews/published":     {"reviews", goesOn, liveWebsite},
	"pages email":                {"campaigns", goesOn, "whoever wants no more emails is heard, always"},

	"wiring assistantdoor/door.go":         {"interface", isCore, ""},
	"wiring branding/branding.go":          {"branding", isCore, ""},
	"wiring discovery/ownersfile/route.go": {"interface", isCore, ""},
	"wiring email/email.go":                {"email", isCore, ""},
	"wiring interface/store/wiring.go":     {"interface", isCore, ""},
	"wiring work/work.go":                  {"work", isCore, ""},
	"wiring campaigns/linkkey.go":          {"campaigns", goesOn, "it starts nothing by itself"},
	"wiring deployables/publisher.go":      {"deployables", goesOn, "it starts nothing by itself"},
	"wiring deployables/sandbox.go":        {"deployables", goesOn, "it starts nothing by itself"},
	"wiring deployables/sites_wiring.go":   {"deployables", goesOn, liveWebsite},
	"wiring fleet/provider.go":             {"fleet", goesOn, "it clears up, and its routes ask"},
	"wiring pipelines/runtime.go":          {"pipelines", goesOn, "it starts nothing by itself"},
	"wiring wholesale/wholesale.go":        {"wholesale", goesOn, "it starts nothing by itself"},

	"route assistantdoor/door.go":         {"interface", isCore, ""},
	"route discovery/ownersfile/route.go": {"interface", isCore, ""},
	"route interface/store/wiring.go":     {"interface", isCore, ""},
	"route campaigns/linkkey.go":          {"campaigns", goesOn, "a report of a bounced email counts for core letters too"},
	"route deployables/build/build.go":    {"deployables", stops, ""},
	"route deployables/sites_wiring.go":   {"deployables", goesOn, liveWebsite + "; its sandbox asks who may build"},
	"route fleet/cockpit_http.go":         {"fleet", closes, ""},
	"route fleet/provider.go":             {"fleet", closes, ""},

	"component deployables/health_wiring.go": {"deployables", goesOn, "it counts the visits of live websites"},
	"component fleet/provider.go":            {"fleet", goesOn, "it clears up and tells pages of changes"},

	"program commerce-reader":  {"commerce", stops, ""},
	"program wholesale-access": {"wholesale", stops, ""},
	"program pipeline-worker":  {"pipelines", goesOn, "it ends what has begun, and the schedule closes what is only queued"},
	"program pipeline-ready":   {"pipelines", goesOn, "it says whether that worker runs"},

	"builtin campaigns.campaignActiveJourneys":           {"campaigns", stops, ""},
	"builtin campaigns.campaignJourneyAdvance":           {"campaigns", stops, ""},
	"builtin campaigns.campaignJourneyAwaitConfirmation": {"campaigns", stops, ""},
	"builtin campaigns.campaignJourneyComplete":          {"campaigns", stops, ""},
	"builtin campaigns.campaignJourneyExit":              {"campaigns", stops, ""},
	"builtin campaigns.campaignJourneySend":              {"campaigns", stops, ""},
	"builtin campaigns.campaignJourneySweep":             {"campaigns", stops, ""},
	"builtin campaigns.campaignJourneyWait":              {"campaigns", stops, ""},
	"builtin campaigns.campaignJourneysToRetire":         {"campaigns", goesOn, "it ends what a person has archived"},
	"builtin campaigns.campaignRetireJourney":            {"campaigns", goesOn, "it ends what a person has archived"},
	"builtin campaigns.campaignRunJourney":               {"campaigns", stops, ""},
	"builtin campaigns.campaignSubscribe":                {"campaigns", closes, ""},

	"builtin deployables.customDomainReconcile":           {"deployables", goesOn, "a live address keeps its certificate"},
	"builtin deployables.deployableChange":                {"deployables", person, ""},
	"builtin deployables.deployableInventory":             {"deployables", person, ""},
	"builtin deployables.deployablePlacement":             {"deployables", person, ""},
	"builtin deployables.deployableSection":               {"deployables", person, ""},
	"builtin deployables.deployableSource":                {"deployables", person, ""},
	"builtin deployables.packageReconcileDeployedVersion": {"deployables", goesOn, "it keeps a version in step and starts nothing"},
	"builtin deployables.publishedProductReviews":         {"reviews", goesOn, liveWebsite},
	"builtin deployables.reviewsDraftFromLink":            {"reviews", closes, ""},
	"builtin deployables.reviewsSubmitFromLink":           {"reviews", closes, ""},
	"builtin deployables.siteSandboxAuthorizeBrowser":     {"deployables", person, ""},

	"builtin email.emailOperationSweep":            {"email", isCore, ""},
	"builtin pipelines.packagePollUpstream":        {"pipelines", stops, ""},
	"builtin wholesale.wholesaleAcceptTerms":       {"wholesale", closes, ""},
	"builtin wholesale.wholesaleMailApplicants":    {"wholesale", stops, ""},
	"builtin wholesale.wholesaleNotifyTeam":        {"wholesale", stops, ""},
	"builtin wholesale.wholesaleReadPriceSheet":    {"wholesale", closes, ""},
	"builtin wholesale.wholesaleReadTerms":         {"wholesale", closes, ""},
	"builtin wholesale.wholesaleSetEmails":         {"wholesale", person, ""},
	"builtin wholesale.wholesaleSubmitApplication": {"wholesale", closes, ""},
	"builtin wholesale.wholesaleSyncAccess":        {"wholesale", stops, ""},
}

func TestEverythingWithoutAPersonHasItsFate(t *testing.T) {
	offers := map[string]auth.Offer{}
	for _, app := range auth.Permissions() {
		offers[app.App] = app.Offer
	}
	there := runsByItself(t, repository)
	for _, what := range there {
		if _, ok := withoutTheApp[what]; !ok {
			t.Errorf("%s: what becomes of it when the instance does not have its app? Give it a line in withoutTheApp", what)
		}
	}
	for what, is := range withoutTheApp {
		if !slices.Contains(there, what) {
			t.Errorf("%s: it is gone, and still has a line", what)
		}
		if offers[is.app] == 0 || (is.is == isCore) != (offers[is.app] == auth.Core) || (is.is == goesOn) != (is.why != "") {
			t.Errorf("%s: %+v, and the app's offer is %v", what, is, offers[is.app])
		}
	}
}

// Which app is in which bundle. All others are core.
func TestTheBundlesOfTheseApps(t *testing.T) {
	want := map[string]string{"deployables": "deployables", "pipelines": "deployables", "commerce": "commerce", "wholesale": "commerce",
		"reviews": "commerce", "campaigns": "campaigns", "fleet": "fleet"}
	if got := auth.Bundles(); !maps.Equal(got, want) {
		t.Errorf("the bundles are %v", got)
	}
	if err := memql.CheckLicensedApps(); err != nil {
		t.Error(err)
	}
}

// A new one of each sort is found.
func TestWhatRunsByItselfIsFound(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"new/new.go": `package fresh
func init() { app.RegisterWiring("fresh", func(w *app.Wiring) error { w.AddComponent(c); w.OnChange(f); w.Handle(app.Route{}); return w.Handle(second) }); mux.Handle("/", h) }`,
		"new/main.go": `package main
import "os"
func main() { if len(os.Args) == 2 && os.Args[1] == "one" { return }; if "four" == os.Args[1] { return }; switch os.Args[1] { case "two", "three": }; switch other { case "none": } }`,
		"new/new_test.go":           `package fresh; func f() { w.Handle(r) }`,
		"new/automations.memql":     "/// One.\n@trigger(schedule=\"0 * * * * *\")\n@mode(single)\nautomation sweepFresh {\n}\n@template\nautomation part {\n}\n",
		"new/testdata/other/dep.go": `package other; func f() { w.Handle(r) }`,
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"automation sweepFresh", "change new/new.go", "component new/new.go",
		"program four", "program one", "program three", "program two", "route new/new.go", "route new/new.go, again", "wiring new/new.go"}
	if got := inTheFiles(t, root); !slices.Equal(got, want) {
		t.Errorf("found %q", got)
	}
}

func runsByItself(t *testing.T, root string) []string {
	t.Helper()
	all := append(inTheFiles(t, root), shopper.Declared()...)
	for name := range withoutARight { // held to the program by TestEachBuiltinAsksForARight
		all = append(all, "builtin "+name)
	}
	for name := range memql.OpenByPlace() {
		all = append(all, "builtin "+name)
	}
	slices.Sort(all)
	return slices.Compact(all)
}

var triggered = regexp.MustCompile(`(?m)^@trigger\([^\n]*\n(?:(?:@|///)[^\n]*\n)*automation (\w+)`)

// programs are the words that a program of this folder goes by when it is started with one, which
// has it do something else than run a node.
func programs(file *ast.File) (words []string) {
	argument := func(e ast.Expr) bool {
		at, ok := e.(*ast.IndexExpr)
		if !ok {
			return false
		}
		args, ok := at.X.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		of, ok := args.X.(*ast.Ident)
		return ok && of.Name == "os" && args.Sel.Name == "Args"
	}
	add := func(e ast.Expr) {
		if said, ok := e.(*ast.BasicLit); ok {
			if word, err := strconv.Unquote(said.Value); err == nil {
				words = append(words, word)
			}
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BinaryExpr:
			if argument(n.X) {
				add(n.Y)
			}
			if argument(n.Y) {
				add(n.X)
			}
		case *ast.SwitchStmt:
			if n.Tag != nil && argument(n.Tag) {
				for _, one := range n.Body.List {
					for _, word := range one.(*ast.CaseClause).List {
						add(word)
					}
				}
			}
		}
		return true
	})
	return words
}

// inTheFiles finds the automations with a trigger, the other programs that the node program is,
// and each call that wires an app, adds a route or a component, or listens for changes. A
// route's Handle takes one argument, unlike that of net/http.
func inTheFiles(t *testing.T, root string) (found []string) {
	t.Helper()
	add := func(what string) {
		for slices.Contains(found, what) {
			what += ", again"
		}
		found = append(found, what)
	}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || slices.Contains([]string{"testdata", "node_modules", "bin", "tests"}, name)) {
				return fs.SkipDir
			}
			return nil
		}
		at, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		at = filepath.ToSlash(at)
		switch {
		case strings.HasSuffix(name, ".memql"):
			text, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			names := triggered.FindAllStringSubmatch(string(text), -1)
			if len(names) != strings.Count("\n"+string(text), "\n@trigger(") {
				t.Errorf("%s: a trigger whose automation is not found", at)
			}
			for _, one := range names {
				add("automation " + one[1])
			}
		case strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go"):
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			if name == "main.go" && !strings.HasPrefix(at, "cmd/") {
				for _, word := range programs(file) {
					add("program " + word)
				}
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				called, ok := call.Fun.(*ast.SelectorExpr)
				switch {
				case !ok:
				case called.Sel.Name == "RegisterWiring":
					add("wiring " + at)
				case called.Sel.Name == "AddComponent":
					add("component " + at)
				case called.Sel.Name == "OnChange":
					add("change " + at)
				case called.Sel.Name == "Handle" && len(call.Args) == 1:
					add("route " + at)
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(found)
	return found
}
