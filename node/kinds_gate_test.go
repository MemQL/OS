package main

// kinds_gate_test.go -- who reads and who writes each kind of record of the
// apps, and whose its records are, written down a second time. It needs no
// database: it reads declarations.
//
// The Engine loads a kind when it says all this, and goes by whatever it says. A
// rule that lets somebody else in is a decision, and so is a kind that is new,
// and each is made in two places: above the kind and here. So is each mutation
// that a client may call: it says who may write with it, and whose the record is
// then.

import (
	"fmt"
	goast "go/ast"
	goparser "go/parser"
	"go/token"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MemQL/Engine/component/auth"
	nodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/language/ast"
	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/dsl"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// rowRules is every kind of record of the apps of this repository, with what
// stands above it about its rows.
var rowRules = map[string]string{
	"v1:branding:brandDefault":           `@serverWritten @rowAuthz(clusterOwner, rankFloor="developer") @belongsTo(account, stated)`,
	"v1:branding:brandKit":               `@serverWritten @rowAuthz(clusterOwner, rankFloor="developer") @belongsTo(account, stated)`,
	"v1:branding:brandKitVersion":        `@serverWritten @rowAuthz(clusterOwner, rankFloor="developer") @belongsTo(account, stated)`,
	"v1:campaigns:audience":              `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:campaigns:consentEvent":          `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:campaigns:delivery":              `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:campaigns:emailLinks":            `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:campaigns:journey":               `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:campaigns:journeyEnrollment":     `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:campaigns:newsletterBinding":     `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:campaigns:newsletterEngagement":  `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:campaigns:newsletterSignup":      `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:campaigns:recipient":             `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:campaigns:senderIdentity":        `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:campaigns:singleSendReceipt":     `@serverWritten @rowAuthz(owner="ownerUserId", gatedQueries) @belongsTo(account, stated)`,
	"v1:campaigns:suppression":           `@serverWritten @rowAuthz(clusterOwner) @belongsTo(account, shared, stated)`,
	"v1:campaigns:template":              `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:deployables:customDomain":        `@rowAuthz(clusterOwner) @belongsTo(account, via="siteId")`,
	"v1:deployables:package":             `@rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:deployables:packageDeployment":   `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:deployables:site":                `@rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, shared, stated)`,
	"v1:deployables:sitePreviewGrant":    `@rowAuthz(owner="ownerUserId", clusterOwner) @belongsTo(account, via="siteId", stays="signin")`,
	"v1:deployables:store":               `@rowAuthz(clusterOwner, rankFloor="developer") @belongsTo(account)`,
	"v1:email:sendOperation":             `@serverWritten @rowAuthz(clusterOwner) @belongsTo(account, shared, stated, stays="transit")`,
	"v1:interface:interfaceAppearance":   `@serverWritten @rowAuthz(owner="firstSetBy", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:interface:interfaceChoice":       `@serverWritten @rowAuthz(owner="firstChosenBy", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:interface:interfaceOwnChoice":    `@serverWritten @rowAuthz(owner="personId", clusterOwner) @belongsTo(account, stated)`,
	"v1:interface:interfacePreference":   `@serverWritten @rowAuthz(owner="personId", clusterOwner) @belongsTo(account, stated)`,
	"v1:interface:interfaceVersion":      `@serverWritten @rowAuthz(owner="madeBy", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:interface:interfaceVote":         `@serverWritten @rowAuthz(owner="voterId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:pipelines:sourceCredential":      `@rowAuthz(owner="ownerUserId", clusterOwner) @belongsTo(cluster)`,
	"v1:wholesale:applicantEmail":        `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:wholesale:applicantLink":         `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:wholesale:application":           `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:wholesale:applicationDecision":   `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:wholesale:applicationNotice":     `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:wholesale:wholesaleEmails":       `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:wholesale:wholesaleProgramEvent": `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:wholesale:wholesaleSettings":     `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:wholesale:wholesaleTeam":         `@serverWritten @rowAuthz(owner="ownerUserId", account="accountId", clusterOwner) @belongsTo(account, stated)`,
	"v1:work:workGoal":                   `@serverWritten @rowAuthz(owner="ownerUserId", clusterOwner) @belongsTo(account, stated)`,
	"v1:work:workRun":                    `@serverWritten @rowAuthz(owner="ownerUserId", clusterOwner) @belongsTo(account, stated)`,
	"v1:work:workStep":                   `@serverWritten @rowAuthz(owner="ownerUserId", clusterOwner) @belongsTo(account, stated)`,
}

// clientWrites is every mutation of these apps that a client may call, behind
// the kind it writes: whether it makes a record or changes one, the gate it
// states, and what it puts into the fields that say whose the record is. One
// without a gate is for whoever may write at all, within the rule of its kind. A
// change that names neither field leaves the record with whom it is, and a new
// record gets its account from the Engine then.
var clientWrites = map[string]string{
	"v1:deployables:customDomain removeCustomDomain":         `update @requiresCapability("execute", "app:deployables/domains")`,
	"v1:deployables:package createPackage":                   `insert @requiresCapability("execute", "app:pipelines/repositories") ownerUserId: actor.userId, accountId: args.accountId`,
	"v1:deployables:package setPackageAutoDeploy":            `update @requiresCapability("execute", "app:pipelines/repositories")`,
	"v1:deployables:site bindSitePreviewStoreIfUnbound":      `update @requiresCapability("execute", "app:deployables/store")`,
	"v1:deployables:site bindSiteStoreIfUnbound":             `update @requiresCapability("execute", "app:deployables/store")`,
	"v1:deployables:site createSite":                         `insert ownerUserId: actor.userId, accountId: args.accountId`,
	"v1:deployables:site promoteSiteCandidate":               `update @requiresCapability("execute", "app:deployables/publish")`,
	"v1:deployables:site setSiteCandidate":                   `update @requiresCapability("execute", "app:deployables/preview")`,
	"v1:deployables:site updateSiteBundle":                   `update`,
	"v1:deployables:site updateSitePreviewBinding":           `update @requiresCapability("execute", "app:deployables/store")`,
	"v1:deployables:site updateSiteSandboxSettings":          `update @requiresCapability("execute", "app:deployables/preview")`,
	"v1:deployables:site updateSiteSettings":                 `update`,
	"v1:deployables:site updateSiteShopperForms":             `update`,
	"v1:deployables:site updateSiteStatus":                   `update @requiresCapability("execute", "app:deployables/publish")`,
	"v1:deployables:site updateSiteStoreBinding":             `update @requiresCapability("execute", "app:deployables/store")`,
	"v1:deployables:site updateSiteStoreSettings":            `update`,
	"v1:deployables:sitePreviewGrant revokeSitePreviewGrant": `update @requiresCapability("execute", "app:deployables/preview")`,
	"v1:deployables:store createStore":                       `insert`,
	"v1:deployables:store updateStore":                       `update`,
	"v1:pipelines:sourceCredential revokeSourceCredential":   `update`,
}

func TestEveryKindOfTheAppsSaysWhoReadsAndWritesItAsListed(t *testing.T) {
	for _, problem := range kindsOtherwiseThanListed(t, appsFromElsewhere(t, repository)) {
		t.Error(problem)
	}
}

func TestEveryMutationThatAClientMayCallIsListed(t *testing.T) {
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "")
	for _, problem := range otherwiseThanListed("clientWrites", clientWritesOf(t, engine, appsFromElsewhere(t, repository)), clientWrites) {
		t.Error(problem)
	}
}

// The kinds here are made up, so that a rule broken above is told once.
func TestTheListOfKindsNoticesAChange(t *testing.T) {
	const folder, note = "v1:notes:folder", "v1:notes:note"
	listed := map[string]string{
		folder: `@rowAuthz(clusterOwner) @belongsTo(cluster)`,
		note:   `@serverWritten @rowAuthz(owner="writtenBy") @belongsTo(account, stated)`,
	}
	for what, tc := range map[string]struct {
		change func(kinds map[string]*nodes.Concept)
		want   string // how the one problem begins, "" for none
	}{
		"nothing is changed": {func(map[string]*nodes.Concept) {}, ""},
		"a kind is not the server's to write any more": {
			func(kinds map[string]*nodes.Concept) { kinds[note].ServerWritten = false },
			note + ` says @rowAuthz(owner="writtenBy") @belongsTo(account, stated), and rowRules has @serverWritten @rowAuthz(owner="writtenBy") @belongsTo(account, stated).`},
		"a client may write it with two mutations": {
			func(kinds map[string]*nodes.Concept) { kinds[note].WrittenThrough = []string{"keepNote", "dropNote"} },
			note + ` says @serverWritten(through="keepNote, dropNote") @rowAuthz(owner="writtenBy") @belongsTo(account, stated), and `},
		"the cluster owner may write it": {
			func(kinds map[string]*nodes.Concept) { kinds[note].ClusterOwnerWritten = true },
			note + ` says @serverWritten(clusterOwner) @rowAuthz(owner="writtenBy") @belongsTo(account, stated), and `},
		"its rows are the cluster's": {
			func(kinds map[string]*nodes.Concept) {
				kinds[note].BelongsTo = &parser.BelongsToDecl{Scope: parser.BelongsToCluster}
			},
			note + ` says @serverWritten @rowAuthz(owner="writtenBy") @belongsTo(cluster), and rowRules has @serverWritten @rowAuthz(owner="writtenBy") @belongsTo(account, stated).`},
		"a role is let in": {
			func(kinds map[string]*nodes.Concept) { kinds[folder].RowAuthz.RankFloor = "reader" },
			folder + ` says @rowAuthz(clusterOwner, rankFloor="reader") @belongsTo(cluster), and rowRules has @rowAuthz(clusterOwner) @belongsTo(cluster).`},
		"a kind is new": {
			func(kinds map[string]*nodes.Concept) { kinds["v1:notes:tag"] = kinds[folder] },
			"v1:notes:tag says @rowAuthz(clusterOwner) @belongsTo(cluster) and is not in rowRules."},
		"a kind is gone": {
			func(kinds map[string]*nodes.Concept) { delete(kinds, note) },
			note + " is in rowRules alone."},
	} {
		t.Run(what, func(t *testing.T) {
			kinds := map[string]*nodes.Concept{
				folder: {RowAuthz: &parser.RowAuthzDecl{Tier: parser.RowAuthzClusterOwner}, BelongsTo: &parser.BelongsToDecl{Scope: parser.BelongsToCluster}},
				note: {ServerWritten: true, RowAuthz: &parser.RowAuthzDecl{Tier: parser.RowAuthzOwned, Owner: "writtenBy"},
					BelongsTo: &parser.BelongsToDecl{Scope: parser.BelongsToAccount, Stated: true}},
			}
			tc.change(kinds)
			problems := otherwiseThanListed("rowRules", rowRulesOf(kinds), listed)
			if tc.want == "" && len(problems) == 0 {
				return
			}
			if tc.want == "" || len(problems) != 1 || !strings.HasPrefix(problems[0], tc.want) {
				t.Errorf("want one problem that begins %q, got %q", tc.want, problems)
			}
		})
	}
}

func TestAKindThatAnAccountReadsHasAnApp(t *testing.T) {
	const run, own, store = "v1:madeup:run", "v1:madeup:own", "v1:madeup:store"
	kinds := map[string]*nodes.Concept{
		run:   {RowAuthz: &parser.RowAuthzDecl{Tier: parser.RowAuthzOwned, Owner: "startedBy", Account: "accountId"}},
		own:   {RowAuthz: &parser.RowAuthzDecl{Tier: parser.RowAuthzOwned, Owner: "writtenBy"}},
		store: {},
	}
	const told = run + ` is read by an account's members and registered for no app. Where the app madeup registers its tree, add memql.RegisterOrganizationOwned("` + run + `", "app:madeup")`
	if problems := readWithoutAnApp(kinds); !slices.Equal(problems, []string{told}) {
		t.Errorf("without a registration: %q", problems)
	}
	memql.RegisterOrganizationOwned(run, "app:madeup")
	t.Cleanup(func() { memql.UnregisterOrganizationOwned(run) })
	if problems := readWithoutAnApp(kinds); len(problems) != 0 {
		t.Errorf("with one: %q", problems)
	}
}

func TestAKindIsRegisteredForItsOwnApp(t *testing.T) {
	const run = "v1:madeup:run"
	memql.RegisterOrganizationOwned(run, "app:madeup")
	t.Cleanup(func() { memql.UnregisterOrganizationOwned(run) })
	const inWords = " Name the app of its folder there, \"app:madeup\", in words or by a constant of the same file"
	for what, tc := range map[string]struct{ code, want string }{
		"in words":           {`func init() { memql.RegisterOrganizationOwned(run, "app:madeup") }`, ""},
		"by a constant":      {`const all, resource = 1, "app:madeup"` + "\n" + `func init() { memql.RegisterOrganizationOwned(run, resource) }`, ""},
		"for another app":    {`func init() { memql.RegisterOrganizationOwned(run, "app:notes") }`, `madeup/rows/rows.go:3 registers a kind for "app:notes".` + inWords},
		"in a wrong letter":  {`func init() { memql.RegisterOrganizationOwned(run, "app:madeupp") }`, `madeup/rows/rows.go:3 registers a kind for "app:madeupp".` + inWords},
		"by a name far away": {`func init() { memql.RegisterOrganizationOwned(run, rows.Resource) }`, `madeup/rows/rows.go:3 registers a kind for rows.Resource.` + inWords},
		"somewhere else":     {`func init() {}`, "madeup has kinds that are registered for an app, and nothing in its folder registers one"},
	} {
		t.Run(what, func(t *testing.T) {
			tree := fstest.MapFS{
				"madeup/rows/rows.go":      {Data: []byte("package rows\n\n" + tc.code + "\n")},
				"madeup/rows/rows_test.go": {Data: []byte("package rows\n\n" + `func again() { memql.RegisterOrganizationOwned(run, "app:other") }` + "\n")},
			}
			var want []string
			if tc.want != "" {
				want = []string{tc.want}
			}
			if problems := registeredForAnotherApp(t, tree, map[string]*nodes.Concept{run: {}, "v1:notes:note": {}}); !slices.Equal(problems, want) {
				t.Errorf("it says %q, want %q", problems, want)
			}
		})
	}
}

// The mutation here is made up as well.
func TestTheListOfMutationsNoticesAChange(t *testing.T) {
	from := func(whom, field string) any { return &ast.MemberExpr{Object: &ast.IdentExpr{Name: whom}, Field: field} }
	const listed = `insert @requiresCapability("execute", "app:notes/keep") writtenBy: actor.userId, accountId: args.accountId`
	for what, tc := range map[string]struct {
		change func(keep *memql.Function, payload map[string]any)
		want   string
	}{
		"nothing is changed": {func(*memql.Function, map[string]any) {}, listed},
		"the caller says whose it is": {
			func(_ *memql.Function, payload map[string]any) { payload["writtenBy"] = from("args", "writer") },
			`insert @requiresCapability("execute", "app:notes/keep") writtenBy: args.writer, accountId: args.accountId`},
		"it says nothing of whose it is": {
			func(_ *memql.Function, payload map[string]any) { clear(payload) },
			`insert @requiresCapability("execute", "app:notes/keep")`},
		"the caller gives the whole record": {
			func(keep *memql.Function, payload map[string]any) {
				keep.MutationTemplate.PayloadTemplate = from("args", "note")
				keep.MutationTemplate.PayloadOverlayTemplate = map[string]any{"writtenBy": payload["writtenBy"]}
			},
			`insert @requiresCapability("execute", "app:notes/keep") all of args.note, writtenBy: actor.userId`},
		"it changes a record": {
			func(keep *memql.Function, _ map[string]any) { keep.MutationTemplate.Kind = ast.MutationKindUpdate },
			strings.Replace(listed, "insert", "update", 1)},
		"its gate is gone": {
			func(keep *memql.Function, _ map[string]any) { keep.RequiresCapability = memql.CapabilityRequirement{} },
			`insert writtenBy: actor.userId, accountId: args.accountId`},
		"a rank will do": {
			func(keep *memql.Function, _ map[string]any) {
				keep.RequiresCapability, keep.RequiresRank = memql.CapabilityRequirement{}, "user"
			},
			`insert @requiresRank("user") writtenBy: actor.userId, accountId: args.accountId`},
	} {
		payload := map[string]any{"text": from("args", "text"), "writtenBy": from("actor", "userId"), "accountId": from("args", "accountId")}
		keep := &memql.Function{
			RequiresCapability: memql.CapabilityRequirement{Verb: "execute", Resource: "app:notes/keep"},
			MutationTemplate:   &memql.FunctionMutationTemplate{Kind: ast.MutationKindInsert, PayloadTemplate: payload},
		}
		tc.change(keep, payload)
		if says := clientWrite(keep, &nodes.Concept{RowAuthz: &parser.RowAuthzDecl{Tier: parser.RowAuthzOwned, Owner: "writtenBy"}}); says != tc.want {
			t.Errorf("%s: it says %s, want %s", what, says, tc.want)
		}
	}
}

// kindsOtherwiseThanListed loads what a node of this program loads and compares
// the kinds of the apps with rowRules, those of the apps from elsewhere aside.
// Whether a kind has an app is asked of theirs too. A kind that was left out is
// one more problem: the loader says what is missing above it.
func kindsOtherwiseThanListed(t *testing.T, elsewhere map[string]bool) (problems []string) {
	t.Helper()
	t.Setenv("MEMQL_DSL_PATH", "")
	_, left, err := memql.LoadUnifiedConceptsWithSkips(slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	app := func(file string) string {
		folder, _, _ := strings.Cut(file, "/")
		return folder
	}
	for _, kind := range left {
		if !elsewhere[app(kind.File)] {
			problems = append(problems, fmt.Sprintf("%s: %s", kind.File, kind))
		}
	}
	kinds := nodes.All()
	maps.DeleteFunc(kinds, func(_ string, kind *nodes.Concept) bool { return dsl.IsCoreDomain(app(kind.DeclaredIn)) })
	problems = append(problems, readWithoutAnApp(kinds)...)
	maps.DeleteFunc(kinds, func(_ string, kind *nodes.Concept) bool { return elsewhere[app(kind.DeclaredIn)] })
	problems = append(problems, registeredForAnotherApp(t, os.DirFS(repository), kinds)...)
	return append(problems, otherwiseThanListed("rowRules", rowRulesOf(kinds), rowRules)...)
}

// readWithoutAnApp names the kinds that whoever is in the account of a row reads
// and that are registered for no app. Nobody would be asked for the app then. The
// loader takes such a kind as it is, so an app from elsewhere is told here as well.
func readWithoutAnApp(kinds map[string]*nodes.Concept) (problems []string) {
	for _, name := range slices.Sorted(maps.Keys(kinds)) {
		if rule := kinds[name].RowAuthz; rule != nil && rule.Account != "" && !memql.HasOrganizationBoundary(name) {
			app := strings.Split(name, ":")[1]
			problems = append(problems, fmt.Sprintf("%s is read by an account's members and registered for no app. Where the app %s registers its tree, add memql.RegisterOrganizationOwned(%q, %q)", name, app, name, "app:"+app))
		}
	}
	return problems
}

// registeredForAnotherApp names each place where the Go code in an app's folder
// registers a kind for another app than its own. Whoever has that one would be let
// in, and whoever has the kind's own app would not. The Engine does not tell for
// which app a kind is registered, so this reads the calls: which app each names,
// and not which kinds it is made for.
func registeredForAnotherApp(t *testing.T, root fs.FS, kinds map[string]*nodes.Concept) (problems []string) {
	t.Helper()
	apps := map[string]bool{}
	for name := range kinds {
		if memql.HasOrganizationBoundary(name) {
			apps[strings.Split(name, ":")[1]] = true
		}
	}
	for _, app := range slices.Sorted(maps.Keys(apps)) {
		own, found := strconv.Quote("app:"+app), false
		if err := fs.WalkDir(root, app, func(file string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || path.Ext(file) != ".go" || strings.HasSuffix(file, "_test.go") {
				return err
			}
			text, err := fs.ReadFile(root, file)
			if err != nil {
				return err
			}
			files := token.NewFileSet()
			code, err := goparser.ParseFile(files, file, text, goparser.SkipObjectResolution)
			if err != nil {
				return err
			}
			constants := map[string]goast.Expr{}
			var calls []*goast.CallExpr
			goast.Inspect(code, func(at goast.Node) bool {
				switch at := at.(type) {
				case *goast.ValueSpec:
					for n, value := range at.Values {
						constants[at.Names[n].Name] = value
					}
				case *goast.CallExpr:
					if called, ok := at.Fun.(*goast.SelectorExpr); ok && called.Sel.Name == "RegisterOrganizationOwned" && len(at.Args) == 2 {
						calls = append(calls, at)
					}
				}
				return true
			})
			for _, call := range calls {
				found = true
				resource := call.Args[1]
				if name, ok := resource.(*goast.Ident); ok && constants[name.Name] != nil {
					resource = constants[name.Name]
				}
				start, end := files.Position(resource.Pos()).Offset, files.Position(resource.End()).Offset
				if says := string(text[start:end]); says != own {
					problems = append(problems, fmt.Sprintf("%s:%d registers a kind for %s. Name the app of its folder there, %s, in words or by a constant of the same file", file, files.Position(call.Pos()).Line, says, own))
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if !found {
			problems = append(problems, app+" has kinds that are registered for an app, and nothing in its folder registers one")
		}
	}
	return problems
}

func rowRulesOf(kinds map[string]*nodes.Concept) map[string]string {
	says := map[string]string{}
	for name, kind := range kinds {
		says[name] = rowRule(kind)
	}
	return says
}

// otherwiseThanListed compares what is loaded with the list of that name, both
// ways, and says of each that differs what to do.
func otherwiseThanListed(list string, loaded, listed map[string]string) (problems []string) {
	for _, name := range slices.Sorted(maps.Keys(loaded)) {
		if there, ok := listed[name]; !ok {
			problems = append(problems, fmt.Sprintf("%s says %s and is not in %s. Add it there, in these words", name, loaded[name], list))
		} else if there != loaded[name] {
			problems = append(problems, fmt.Sprintf("%s says %s, and %s has %s. If somebody else is to read, write or call it, change both places", name, loaded[name], list, there))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(listed)) {
		if _, ok := loaded[name]; !ok {
			problems = append(problems, fmt.Sprintf("%s is in %s alone. If it is meant to go, take its line out", name, list))
		}
	}
	return problems
}

// rowRule is what a kind says of its rows: that the server writes them, where it
// does, with whoever else may, who reads them, and whose they are.
func rowRule(kind *nodes.Concept) string {
	var says []string
	if kind.ServerWritten {
		var others []string
		if kind.ClusterOwnerWritten {
			others = append(others, "clusterOwner")
		}
		if len(kind.WrittenThrough) > 0 {
			others = append(others, fmt.Sprintf("through=%q", strings.Join(kind.WrittenThrough, ", ")))
		}
		annotation := "@serverWritten"
		if len(others) > 0 {
			annotation += "(" + strings.Join(others, ", ") + ")"
		}
		says = append(says, annotation)
	}
	if kind.RowAuthz != nil {
		readers, err := parser.FormatRowAuthz(*kind.RowAuthz)
		if err != nil {
			readers = err.Error()
		}
		says = append(says, readers)
	}
	if kind.BelongsTo != nil {
		says = append(says, parser.FormatBelongsTo(*kind.BelongsTo))
	}
	return strings.Join(says, " ")
}

// clientWritesOf is each mutation that a client may call, as clientWrites has
// them, those of the apps from elsewhere aside.
func clientWritesOf(t *testing.T, engine *memql.MemQLEngine, elsewhere map[string]bool) map[string]string {
	t.Helper()
	says := map[string]string{}
	for _, f := range engine.Functions().Snapshot() {
		if _, may := clientMayCall(f, elsewhere); !may || f.FunctionKind != "mutation" {
			continue
		}
		kind, err := engine.Concepts().Get(f.BoundConcept)
		if err != nil {
			t.Fatal(f.Name, err)
		}
		says[f.BoundConcept+" "+f.Name] = clientWrite(f, kind)
	}
	return says
}

// clientMayCall is the app of a function, and whether a client may call it. That
// is said of no app from elsewhere and of nothing of the Engine's own.
func clientMayCall(f *memql.Function, elsewhere map[string]bool) (app string, may bool) {
	app, _, _ = strings.Cut(strings.TrimPrefix(f.Origin, "unified:"), "/")
	return app, f.Enabled && !f.ServerOnly && !dsl.IsCoreDomain(app) && !elsewhere[app]
}

// gates are those that a function states for whoever calls it.
func gates(f *memql.Function) (says []string) {
	if f.RequiresRank != "" {
		says = append(says, fmt.Sprintf("@requiresRank(%q)", f.RequiresRank))
	}
	if gate := f.RequiresCapability; gate != (memql.CapabilityRequirement{}) {
		says = append(says, fmt.Sprintf("@requiresCapability(%q, %q)", gate.Verb, gate.Resource))
	}
	return says
}

// clientWrite is what a mutation says of who may write its kind with it and
// whose the record is then.
func clientWrite(mutation *memql.Function, kind *nodes.Concept) string {
	template := mutation.MutationTemplate
	says := append([]string{string(template.Kind)}, gates(mutation)...)
	var whose []string
	payload, fields := template.PayloadTemplate.(map[string]any)
	if !fields {
		whose = append(whose, "all of "+written(template.PayloadTemplate))
	}
	for _, field := range []string{kind.RowAuthz.Owner, "accountId"} {
		value, ok := template.PayloadOverlayTemplate[field]
		if !ok {
			value, ok = payload[field]
		}
		if ok {
			whose = append(whose, field+": "+written(value))
		}
	}
	return strings.TrimSpace(strings.Join(says, " ") + " " + strings.Join(whose, ", "))
}

// written is a value as its mutation has it.
func written(value any) string {
	if expression, ok := value.(ast.ExpressionNode); ok {
		return ast.FormatExpr(expression)
	}
	return fmt.Sprint(value)
}
