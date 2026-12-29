package main

// page_gate_test.go -- which permission each part of a website's page takes where places
// decide, and each change that is made there, written down a second time. Two calls do them
// all (clientCalls), so the calls gate doesn't see it when one is new.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	memorynodes "github.com/MemQL/Engine/component/database/memory-nodes"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/deployables"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// pageTakes has by part of the page what it takes, and then each permission with the changes
// that take it.
var pageTakes = map[string][]string{
	"release":       {"deployables/see", "deployables/publish: pause resume promote", "deployables/archive: archive bringBack", "deployables/build: recoverSandbox"},
	"settings":      {"deployables/see", "deployables/publish: configure open close", "deployables/build: configureTest"},
	"stores":        {"deployables/store", "deployables/store: bind bindTest registerTestStore"},
	"domains":       {"deployables/see", "deployables/domains: addDomain remove"},
	"siteAccess":    {"deployables/access", "deployables/access: issueAccess issueGuest rotateAccess accessExpiry revokeAccess"},
	"source":        {"deployables/see", "deployables/build: analyze", "pipelines/connect: automation"},
	"history":       {"deployables/see", "deployables/publish: restore", "deployables/build: build recoverBuild cancelAnalysis", "deployables/build + pipelines/connect: discardAnalysis"},
	"buildSettings": {"deployables/build"},
	"tracking": {"pipelines/connect", "pipelines/connect: automation checkSource archiveSource restoreSource runPipeline rerunPipeline rerunFailedPipeline cancelPipeline " +
		"notifyRead notifyAll notifyIssues notifyOff notifyEmail notifyStopEmail notifyDiscord notifyStopDiscord"},
	"sourceConnection": {"pipelines/connect", "pipelines/connect: checkConnection setConnection"},

	"reviews":          {"reviews/decide", onAReview + " eraseReviewer"},
	"reviewWork":       {"reviews/decide", onAReview},
	"waitingReviews":   {"reviews/decide", onAReview},
	"publishedReviews": {"reviews/decide", onAReview},
	"declinedReviews":  {"reviews/decide", onAReview},
	"removedReviews":   {"reviews/decide", onAReview},
	"reviewFollowup":   {"reviews/decide", onAReview},
	"reviewLog":        {"reviews/decide"},
	"reviewSettings":   {"reviews/decide", "reviews/decide: hideReviews exportReviews"},
	"reviewPolicy":     {"reviews/decide", "reviews/decide: setApprover showReviews stopInvitations", "reviews/decide + campaigns/send: startInvitations"},

	"applications":  {"wholesale/see", onAnApplication},
	"wholesaleWork": {"wholesale/decide", onAnApplication},
	"accessPending": {"wholesale/decide", onAnApplication},
	"accessFailed":  {"wholesale/decide", onAnApplication},
	"wholesale": {"wholesale/see", "wholesale/set-up: open close",
		"wholesale/decide: publishTerms publishMapPolicy publishPriceSheet requireTerms requireSignedTerms waiveTerms enableFollowUp disableFollowUp"},
}

const (
	onAReview       = "reviews/decide: publishReview declineReview askToFix escalate removeReview resolveFollowup"
	onAnApplication = "wholesale/decide: approve reject revoke grantVerified grantFailed grantRetry removalVerified removalFailed removalRetry " +
		"recordTerms recordSignedTerms recordFollowUp followUpFailed prepareGrant prepareRemoval prepareTermsNotice prepareApprovalNotice " +
		"prepareRejectionNotice prepareRevocationNotice withdrawTask suppressNotice"
)

func TestEachPartOfAPageTakesItsPermission(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	want, calls := map[string][]string{}, map[string]bool{}
	for part, lines := range pageTakes {
		want["deployableSection, "+part] = lines[:1]
		for _, line := range lines[1:] {
			permissions, changes, _ := strings.Cut(line, ": ")
			for change := range strings.FieldsSeq(changes) {
				want["deployableChange, "+part+": "+change] = strings.Split(permissions, " + ")
			}
		}
	}
	registered := map[string]bool{}
	for _, app := range auth.Permissions() {
		for _, p := range app.Permissions {
			registered[app.App+"/"+p.ID] = true
		}
	}
	takes := deployables.PageTakes()
	for _, line := range slices.Sorted(maps.Keys(takes)) {
		if !slices.Equal(takes[line], want[line]) {
			t.Errorf("%s takes %v, and here %v", line, takes[line], want[line])
		}
		for _, permission := range takes[line] {
			if !registered[permission] {
				t.Errorf("%s takes %s, which no app declares", line, permission)
			}
		}
		call, _, _ := strings.Cut(line, ", ")
		calls[call] = true
	}
	for line := range want {
		if takes[line] == nil {
			t.Errorf("%s: no line in the app", line)
		}
	}
	for _, call := range []string{"deployableSection", "deployableChange"} {
		if !calls[call] || clientCalls["deployables "+call] == "" {
			t.Errorf("%s is not among the calls", call)
		}
	}
	// These are the calls that everybody with a place may make, whatever right they state. Each
	// has to ask for a permission itself.
	if open := slices.Sorted(maps.Keys(memql.OpenByPlace())); !slices.Equal(open, []string{"deployables.deployableChange", "deployables.deployableInventory", "deployables.deployablePlacement", "deployables.deployableSection", "deployables.deployableSource"}) {
		t.Errorf("open by place are %v", open)
	}
}

// Somebody with one permission for a part of a page gets that part from the Engine and from the
// catalogue, and nothing else of the website. Their agent provider gets no part of a page.
func TestAPartOfAPageTakesNothingElse(t *testing.T) {
	discoverytest.RolesDecide(t)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_PRODUCT_REVIEWS", "on")
	const reads = "deployableSection"
	rows := slices.Concat(
		discoverytest.OnTheTeam("reviews", auth.PlaceMember, "reviews/decide"),
		discoverytest.OnTheTeam("wholesale", auth.PlaceMember, "wholesale/see"),
		discoverytest.OnTheTeam("nothing", auth.PlaceMember),
		[]discoverytest.Row{{Kind: "v1:deployables:site", ID: "web", Fields: map[string]any{"accountId": "v1:accounts:account:self", "hostname": "web.example.test", "status": "live",
			"kind": "shopify_storefront", "binding": map[string]any{"storeId": "store"}}}})
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "", rows...)
	discoverytest.Plugin(t, engine, "packages")
	section := func(ctx context.Context, name string) error {
		_, err := discoverytest.Builtin(ctx, engine, reads, map[string]any{"accountId": "self", "siteId": "web", "section": name})
		return err
	}
	change := func(ctx context.Context, name, does string) error {
		_, err := discoverytest.Builtin(ctx, engine, "deployableChange", map[string]any{"accountId": "self", "siteId": "web", "section": name, "operation": does, "revision": "r"})
		return err
	}
	as := func(who string) context.Context { return discoverytest.CallOf(who, auth.RoleMember, "self", nil) }
	// The permission is the handler's to miss, and the right to see websites the Engine's.
	byHandler := func(err error) bool { return err != nil && strings.Contains(err.Error(), "this takes the permission") }
	byEngine := func(err error) bool { return err != nil && strings.Contains(err.Error(), "read on app:deployables") }
	if err := section(as("reviews"), "release"); !byEngine(err) {
		t.Errorf("with the switch off: %v", err)
	}
	t.Cleanup(auth.SetPlacesDecide(true))
	for _, c := range []struct{ who, part, does, other string }{{"reviews", "reviewSettings", "hideReviews", "wholesale"}, {"wholesale", "wholesale", "", "reviewSettings"}, {"nothing", "", "", "reviewSettings"}} {
		if c.part != "" {
			if err := section(as(c.who), c.part); byEngine(err) || byHandler(err) || c.who == "wholesale" && err != nil {
				t.Errorf("%s asks for %s: %v", c.who, c.part, err)
			}
		}
		if c.does != "" {
			if err := change(as(c.who), c.part, c.does); byEngine(err) || byHandler(err) {
				t.Errorf("%s asks for %s: %v", c.who, c.does, err)
			}
		}
		for _, part := range []string{c.other, "release"} {
			if err := section(as(c.who), part); !byHandler(err) {
				t.Errorf("%s asks for %s: %v", c.who, part, err)
			}
		}
		if err := change(as(c.who), "release", "pause"); !byHandler(err) {
			t.Errorf("%s turns the website off: %v", c.who, err)
		}
		if _, err := discoverytest.Builtin(as(c.who), engine, "deployableDetails", map[string]any{"accountId": "self", "siteId": "web"}); !byEngine(err) {
			t.Errorf("%s asks for the website: %v", c.who, err)
		}

		apps, err := discovery.Read(as(c.who), engine, "myApps", nil)
		if err != nil || slices.ContainsFunc(apps.Apps, func(a discovery.Summary) bool { return a.ID == "deployables" }) != (c.part != "") {
			t.Errorf("%s is offered %+v, %v", c.who, apps.Apps, err)
		}
		if c.part == "" {
			continue
		}
		app, err := discovery.Read(as(c.who), engine, "appForMe", map[string]any{"app": "deployables", "recordId": "web"})
		if err != nil {
			t.Fatalf("%s: %v", c.who, err)
		}
		var parts []any
		for _, task := range app.App.Tasks {
			if task.Operation != reads && task.Operation != "deployableInventory" {
				t.Errorf("%s is offered %s", c.who, task.ID)
			}
			for _, in := range task.Inputs {
				if in.Name == "section" {
					parts = append(parts, in.Choices...)
				}
			}
		}
		// The engine of this test has no store of reviews. TestReviewsTakeTheirPermissionAlone has.
		if len(app.App.Workflows) > 0 || slices.Contains(parts, any(c.part)) != (c.who == "wholesale") {
			t.Errorf("%s is offered the parts %v and %v", c.who, parts, app.App.Workflows)
		}
		for _, part := range parts {
			if takes := pageTakes[part.(string)]; len(takes) == 0 || takes[0] != map[string]string{"reviews": "reviews/decide", "wholesale": "wholesale/see"}[c.who] {
				t.Errorf("%s is offered %v", c.who, part)
			}
		}

		through := auth.ContextWithAssistantSession(discoverytest.CallOf(c.who, auth.RoleMember, "self", map[string]any{"class": "assistant"}),
			auth.AssistantCaller{UserID: c.who, SessionID: "s1", Label: "helper", Account: "self"})
		if err := section(through, c.part); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("the agent provider of %s asks for %s: %v", c.who, c.part, err)
		}
		if err := change(through, c.part, cmp.Or(c.does, "close")); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("the agent provider of %s changes %s: %v", c.who, c.part, err)
		}
	}
}

// Both calls ask that permission first. Until then nobody learns whether there is such a
// website: one that is there and one that is not are refused alike.
func TestAPageAsksBeforeItReads(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	takes, permissions := deployables.PageTakes(), map[string]bool{}
	for _, some := range takes {
		for _, permission := range some {
			permissions[permission] = true
		}
	}
	all := slices.Sorted(maps.Keys(permissions))
	needs := map[string]string{} // the permission that another one needs
	for _, app := range auth.Permissions() {
		for _, p := range app.Permissions {
			if p.Needs != "" {
				needs[app.App+"/"+p.ID] = app.App + "/" + p.Needs
			}
		}
	}
	person := func(permission string) string { return "without-" + strings.ReplaceAll(permission, "/", "-") }
	rows := append(discoverytest.OnTheTeam("with-all", auth.PlaceMember, append(all, "pipelines/see", "campaigns/see")...),
		discoverytest.Row{Kind: "v1:deployables:site", ID: "web", Fields: map[string]any{"accountId": "v1:accounts:account:self", "hostname": "web.example.test", "status": "live"}})
	for _, permission := range all {
		others := slices.DeleteFunc(slices.Clone(append(all, "pipelines/see", "campaigns/see")), func(p string) bool { return p == permission || needs[p] == permission })
		rows = append(rows, discoverytest.OnTheTeam(person(permission), auth.PlaceMember, others...)...)
	}
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "", rows...)
	discoverytest.Plugin(t, engine, "packages")
	handlers := map[string]func(context.Context, map[string]any, int) ([]memorynodes.MemoryNode, error){}
	for _, c := range engine.IntegrationByName("packages").Capabilities() {
		handlers[c.Name] = c.Handler
	}
	ask := func(ctx context.Context, line, site string) error {
		call, rest, _ := strings.Cut(line, ", ")
		section, change, _ := strings.Cut(rest, ": ")
		args := map[string]any{"accountId": "self", "siteId": site, "section": section}
		if call == "deployableChange" {
			args["operation"], args["revision"] = change, "r"
			_, err := handlers["change"](ctx, args, 0)
			return err
		}
		_, err := handlers["section"](ctx, args, 0)
		return err
	}
	as := func(who string) context.Context { return discoverytest.CallOf(who, auth.RoleMember, "self", nil) }
	for _, line := range slices.Sorted(maps.Keys(takes)) {
		for _, permission := range takes[line] {
			there, none := ask(as(person(permission)), line, "web"), ask(as(person(permission)), line, "none")
			if !errors.Is(there, memql.ErrCapabilityNotHeld) || !strings.Contains(there.Error(), "this takes the permission") || none == nil || there.Error() != none.Error() {
				t.Errorf("%s with all but %s: %v, and of a website that is not there: %v", line, permission, there, none)
			}
		}
		if err := ask(as("with-all"), line, "none"); !errors.Is(err, memql.ErrCapabilityNotHeld) || strings.Contains(err.Error(), "permission") {
			t.Errorf("%s with everything, of a website that is not there: %v", line, err)
		}
	}
	for _, line := range []string{"deployableSection, nothing", "deployableChange, release: nothing", "deployableChange, release: close", "deployableChange, reviewLog: escalate"} {
		if err := ask(as("with-all"), line, "web"); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s has no line, and is answered %v", line, err)
		}
	}
	discoverytest.NeverRefused(t, "a part of a page", as("with-all"), func(ctx context.Context) error {
		return discoverytest.Told(ctx, func(ctx context.Context) error { return ask(ctx, "deployableSection, domains", "web") })
	})
}

// Whoever has a part of a website's page gets a list of the websites with that part: their host
// name and the parts, and nothing else of them. No other website is named.
func TestWhoeverHasAPartGetsAListToStartFrom(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	site := func(id, account string, more map[string]any) discoverytest.Row {
		fields := map[string]any{"accountId": "v1:accounts:account:" + account, "hostname": id + ".example.test", "status": "live", "kind": "static", "packageDeployableName": "inner-" + id}
		maps.Copy(fields, more)
		return discoverytest.Row{Kind: "v1:deployables:site", ID: id, Fields: fields}
	}
	store := map[string]any{"kind": "shopify_storefront", "binding": map[string]any{"storeId": "store"}}
	rows := slices.Concat(
		discoverytest.OnTheTeam("sees", auth.PlaceMember, "deployables/see", "wholesale/see"),
		discoverytest.OnTheTeam("wholesale", auth.PlaceMember, "wholesale/see"),
		discoverytest.OnTheTeam("decides", auth.PlaceMember, "wholesale/see", "wholesale/decide"),
		discoverytest.OnTheTeam("connects", auth.PlaceMember, "pipelines/see", "pipelines/connect"),
		discoverytest.OnTheTeam("nothing", auth.PlaceMember, "people/see"),
		[]discoverytest.Row{site("a-plain", "self", nil), site("b-shop", "self", store), site("c-shop", "self", store),
			site("d-built", "self", map[string]any{"packageId": "v1:deployables:package:built"}),
			{Kind: "v1:deployables:package", ID: "built", Fields: map[string]any{"accountId": "v1:accounts:account:self", "name": "built", "sourceKind": "repo",
				"repoUrl": "https://github.com/example/built", "repoRef": "main", "autoDeploy": false, "status": "active", "ownerUserId": "v1:identity:user:sees"}}})
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "", rows...)
	discoverytest.Plugin(t, engine, "packages")
	as := func(who string) context.Context { return discoverytest.CallOf(who, auth.RoleMember, "self", nil) }
	list := func(ctx context.Context, more map[string]any) (map[string]any, error) {
		args := map[string]any{"accountId": "self"}
		maps.Copy(args, more)
		return discoverytest.Builtin(ctx, engine, "deployableInventory", args)
	}
	shop := func(id string, parts ...any) any {
		return map[string]any{"id": id, "label": id + ".example.test", "note": "", "sections": parts}
	}
	for who, want := range map[string][]any{
		"wholesale": {shop("b-shop", "wholesale", "applications"), shop("c-shop", "wholesale", "applications")},
		"decides": {shop("b-shop", "wholesale", "applications", "wholesaleWork", "accessPending", "accessFailed"),
			shop("c-shop", "wholesale", "applications", "wholesaleWork", "accessPending", "accessFailed")},
		// Somebody else added the repository.
		"connects": {shop("d-built", "tracking", "sourceConnection")},
	} {
		got, err := list(as(who), nil)
		records, _ := got["records"].([]any)
		if err != nil || !reflect.DeepEqual(records, want) || got["next"] != nil || (got["canRegister"] == true) != (who == "connects") || got["summary"] != nil {
			t.Errorf("%s gets %v, %v", who, got, err)
		}
		if _, err := list(as(who), map[string]any{"metric": "visits"}); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s asks for visits: %v", who, err)
		}
		app, err := discovery.Read(as(who), engine, "appForMe", map[string]any{"app": "deployables"})
		if err != nil {
			t.Fatalf("%s: %v", who, err)
		}
		at := slices.IndexFunc(app.App.Tasks, func(task discovery.Task) bool { return task.Operation == "deployableInventory" })
		if at < 0 || slices.ContainsFunc(app.App.Tasks[at].Inputs, func(in discovery.Input) bool { return in.Name == "metric" }) {
			t.Errorf("%s is offered %+v", who, app.App.Tasks)
		}
	}
	// An agent provider that names no website is told of what its person may ask of one.
	for who, want := range map[string][]string{"sees": {"deployableDetails", "deployableHealth"}, "wholesale": {}} {
		through := auth.ContextWithAssistantSession(discoverytest.CallOf(who, auth.RoleMember, "self", map[string]any{"class": "assistant"}),
			auth.AssistantCaller{UserID: who, SessionID: "s1", Label: "helper", Account: "self"})
		app, err := discovery.Read(through, engine, "appForMe", map[string]any{"app": "deployables"})
		if err != nil || !slices.Equal(app.App.WithRecord, want) || app.App.WithRecord == nil {
			t.Errorf("the agent provider of %s may ask of a website %v, %v", who, app.App, err)
		}
	}
	if got, err := list(as("sees"), nil); err != nil || !strings.Contains(fmt.Sprint(got["records"]), "inner-a-plain") || strings.Contains(fmt.Sprint(got["records"]), "sections") {
		t.Errorf("whoever sees websites gets %v, %v", got, err)
	}
	if _, err := list(as("nothing"), nil); err == nil || !strings.Contains(err.Error(), `"See websites and apps"`) {
		t.Errorf("whoever has none of it: %v", err)
	}
	for _, c := range engine.IntegrationByName("packages").Capabilities() {
		if c.Name == "inventory" {
			discoverytest.NeverRefused(t, "the list", as("decides"), func(ctx context.Context) error {
				return discoverytest.Told(ctx, func(ctx context.Context) error {
					_, err := c.Handler(ctx, map[string]any{"accountId": "self"}, 0)
					return err
				})
			})
		}
	}
}

// The list of whoever has only a part leaves out what is in the archive, which has no part for
// them. It looks at so many websites at a time and goes on after the last that it looked at, which it names by its id alone.
func TestTheListOfPartsLooksAtSoManyWebsitesAtATime(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_PRODUCT_REVIEWS", "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	repository := func(id string) discoverytest.Row {
		return discoverytest.Row{Kind: "v1:deployables:package", ID: id, Fields: map[string]any{"accountId": "v1:accounts:account:self", "name": id, "sourceKind": "repo",
			"repoUrl": "https://github.com/example/" + id, "repoRef": "main", "autoDeploy": false, "status": "active", "ownerUserId": "v1:identity:user:somebody"}}
	}
	list := func(websites int, built func(int) bool, archived bool) (records []any, pages int, next any) {
		rows := discoverytest.OnTheTeam("connects", auth.PlaceMember, "pipelines/see", "pipelines/connect", "wholesale/see", "wholesale/decide")
		for i := range websites {
			fields := map[string]any{"accountId": "v1:accounts:account:self", "hostname": fmt.Sprintf("w%03d.example.test", i), "status": "live", "kind": "static"}
			if archived {
				fields["status"], fields["kind"], fields["binding"] = "archived", "shopify_storefront", map[string]any{"storeId": "store"}
			}
			if built(i) {
				id := fmt.Sprintf("p%03d", i)
				fields["packageId"] = "v1:deployables:package:" + id
				rows = append(rows, repository(id))
			}
			rows = append(rows, discoverytest.Row{Kind: "v1:deployables:site", ID: fmt.Sprintf("s%03d", i), Fields: fields})
		}
		engine := discoverytest.Instance(t, auth.RoleOwner, false, "", rows...)
		discoverytest.Plugin(t, engine, "packages")
		args := map[string]any{"accountId": "self"}
		for {
			got, err := discoverytest.Builtin(discoverytest.CallOf("connects", auth.RoleMember, "self", nil), engine, "deployableInventory", args)
			if err != nil {
				t.Fatal(err)
			}
			if got["onlyParts"] != true {
				t.Errorf("the list doesn't say that it is of parts: %v", got)
			}
			page, _ := got["records"].([]any)
			if pages++; pages == 1 {
				next = got["next"]
			}
			records = append(records, page...)
			if got["next"] == nil || pages > 20 {
				return records, pages, next
			}
			args["after"] = got["next"]
		}
	}
	if records, _, _ := list(2, func(int) bool { return false }, true); len(records) != 0 {
		t.Errorf("of the archive they get %v", records)
	}
	records, pages, next := list(60, func(i int) bool { return true }, false)
	if len(records) != 60 || pages != 2 || next != "s049" {
		t.Errorf("of 60 websites they get %d on %d pages, and the first goes on after %v", len(records), pages, next)
	}
	records, pages, next = list(230, func(i int) bool { return i == 220 }, false)
	if len(records) != 1 || pages != 2 || next != "s199" {
		t.Errorf("of 230 websites they get %v on %d pages, and the first goes on after %v", records, pages, next)
	}
}

// The form to add a repository, and the page of those without a website, are for whoever may
// connect one. The Engine lets them through, and the handler refuses everybody else.
func TestRepositoriesAreForWhoeverConnectsThem(t *testing.T) {
	discoverytest.RolesDecide(t)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "", slices.Concat(
		discoverytest.OnTheTeam("connects", auth.PlaceMember, "pipelines/see", "pipelines/connect"),
		discoverytest.OnTheTeam("builds", auth.PlaceMember, "pipelines/see", "deployables/see", "deployables/build"),
		discoverytest.OnTheTeam("nothing", auth.PlaceMember))...)
	discoverytest.Plugin(t, engine, "packages")
	discoverytest.Plugin(t, engine, "pipelines")
	for _, call := range []string{"deployableSource", "deployablePlacement"} {
		ask := func(who string) error {
			_, err := discoverytest.Builtin(discoverytest.CallOf(who, auth.RoleMember, "self", nil), engine, call, map[string]any{"accountId": "self"})
			return err
		}
		if err := ask("connects"); err == nil || !strings.Contains(err.Error(), "read on app:deployables") {
			t.Errorf("%s with the switch off: %v", call, err)
		}
		undo := auth.SetPlacesDecide(true)
		if err := ask("connects"); err != nil {
			t.Errorf("%s: %v", call, err)
		}
		for _, who := range []string{"builds", "nothing"} {
			if err := ask(who); !errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), "Connect a repository") {
				t.Errorf("%s for %s: %v", call, who, err)
			}
		}
		discoverytest.NeverRefused(t, call, discoverytest.CallOf("connects", auth.RoleMember, "self", nil), func(ctx context.Context) error {
			return discoverytest.Told(ctx, func(ctx context.Context) error {
				handlers := engine.IntegrationByName("packages").Capabilities()
				at := slices.IndexFunc(handlers, func(c memql.IntegrationCapability) bool {
					return c.Name == map[string]string{"deployableSource": "source", "deployablePlacement": "placement"}[call]
				})
				_, err := handlers[at].Handler(ctx, map[string]any{"accountId": "self"}, 0)
				return err
			})
		})
		undo()
	}
}
