//go:build live

package live

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"

	// The shared reads, served apart from any interface.
	_ "github.com/MemQL/OS/discovery/reads"
)

func discoveryRead(t *testing.T, ctx context.Context, p *livePerson, name string, args map[string]any) string {
	t.Helper()
	rows := p.mustRows(t, ctx, name, call(t, "builtin "+name, args))
	if len(rows) != 1 {
		t.Fatalf("%s answered %d rows", name, len(rows))
	}
	// The transport stamps a fresh timestamp on each result row.
	delete(rows[0], "createdAt")
	raw, err := json.Marshal(rows[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
func discoveryDenied(t *testing.T, ctx context.Context, p *livePerson, name string, args map[string]any) {
	t.Helper()
	if _, err := p.queries.ExecuteNamed(ctx, name, call(t, "builtin "+name, args)); err == nil {
		t.Fatalf("%s should be denied", name)
	}
}

// kindsOf reads the kinds of an appForMe answer. Each must name only tasks
// the same answer offers, and each page must hold only tasks and workflows
// the answer offers. Every task and workflow of the answer must have exactly
// one home, and every kind must be the home of one of its tasks.
func kindsOf(t *testing.T, raw string) map[string]discovery.Kind {
	t.Helper()
	var answer struct{ App discovery.Description }
	if err := json.Unmarshal([]byte(raw), &answer); err != nil {
		t.Fatal(err)
	}
	offered := map[string]bool{}
	for _, task := range answer.App.Tasks {
		offered[task.ID] = true
	}
	kinds := map[string]discovery.Kind{}
	for _, k := range answer.App.Kinds {
		for _, id := range slices.Concat([]string{k.List, k.Read}, k.Create, k.Changes, k.Final, k.Facts) {
			if id != "" && !offered[id] {
				t.Errorf("%s names %s, which the answer does not offer", k.ID, id)
			}
		}
		kinds[k.ID] = k
	}
	flows := map[string]bool{}
	for _, w := range answer.App.Workflows {
		flows[w.ID] = true
	}
	for _, p := range answer.App.Pages {
		if len(p.Tasks) == 0 && len(p.Workflows) == 0 {
			t.Errorf("page %s is sent holding nothing", p.ID)
		}
		for _, id := range p.Tasks {
			if !offered[id] {
				t.Errorf("page %s holds %s, which the answer does not offer", p.ID, id)
			}
		}
		for _, id := range p.Workflows {
			if !flows[id] {
				t.Errorf("page %s holds %s, which the answer does not offer", p.ID, id)
			}
		}
	}
	for _, problem := range discovery.CheckHomes(answer.App) {
		t.Error(problem)
	}
	return kinds
}

// pagesOf reads the pages of an appForMe answer, held to kindsOf's rules.
func pagesOf(t *testing.T, raw string) map[string]discovery.Page {
	t.Helper()
	kindsOf(t, raw)
	var answer struct{ App discovery.Description }
	if err := json.Unmarshal([]byte(raw), &answer); err != nil {
		t.Fatal(err)
	}
	pages := map[string]discovery.Page{}
	for _, p := range answer.App.Pages {
		pages[p.ID] = p
	}
	return pages
}

// sameObjects holds a person's catalogue to each app's own answer: myApps
// names exactly the kinds, in order, that the app's answer sends the same
// person, and its pages in order, leaving out only those that hold nothing
// but tasks the answer carries beyond its bindings, which appForMe alone
// decides. Each answer holds to kindsOf's rules.
func sameObjects(t *testing.T, ctx context.Context, who *livePerson, catalogue string) {
	t.Helper()
	var answer struct{ Apps []discovery.Summary }
	if err := json.Unmarshal([]byte(catalogue), &answer); err != nil || len(answer.Apps) == 0 {
		t.Fatal("no catalogue", err)
	}
	for _, s := range answer.Apps {
		raw := discoveryRead(t, ctx, who, "appForMe", map[string]any{"app": s.ID})
		kindsOf(t, raw)
		var sent struct{ App discovery.Description }
		if err := json.Unmarshal([]byte(raw), &sent); err != nil {
			t.Fatal(err)
		}
		var kinds []discovery.KindName
		for _, k := range sent.App.Kinds {
			kinds = append(kinds, discovery.KindName{ID: k.ID, Name: k.Name, Plural: k.Plural})
		}
		carried := discovery.CarriedTaskIDs(s.ID)
		var pages []discovery.PageName
		for _, p := range sent.App.Pages {
			if len(p.Workflows) > 0 || slices.ContainsFunc(p.Tasks, func(id string) bool { return !slices.Contains(carried, id) }) {
				pages = append(pages, discovery.PageName{ID: p.ID, Name: p.Name})
			}
		}
		if !slices.Equal(s.Kinds, kinds) || !slices.Equal(s.Pages, pages) {
			t.Errorf("myApps names the objects of %s %v %v, and its answer sends %v %v", s.ID, s.Kinds, s.Pages, kinds, pages)
		}
	}
}

// kindNames reads the kind names myApps sends for each app.
func kindNames(t *testing.T, raw string) map[string]string {
	t.Helper()
	var answer struct{ Apps []discovery.Summary }
	if err := json.Unmarshal([]byte(raw), &answer); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, a := range answer.Apps {
		var ids []string
		for _, k := range a.Kinds {
			if k.Name == "" || k.Plural == "" {
				t.Errorf("%s sends %s without its names", a.ID, k.ID)
			}
			ids = append(ids, k.ID)
		}
		names[a.ID] = strings.Join(ids, " ")
	}
	return names
}

func navigationScope(t *testing.T, raw string) string {
	t.Helper()
	var answer struct{ Scope string }
	if json.Unmarshal([]byte(raw), &answer) != nil || len(answer.Scope) != 64 || strings.Trim(answer.Scope, "0123456789abcdef") != "" {
		t.Fatal("no opaque navigation scope")
	}
	return answer.Scope
}

func TestAppDiscoveryLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "discovery"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", "")
	t.Setenv("MEMQL_FLEET", "on")
	t.Setenv("MEMQL_FLEET_PREVIEW", "")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	node, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	viewer := enrol(t, ctx, identity, owner, "viewer")
	viewer.connect(t, ctx, api)
	if strings.Contains(discoveryRead(t, ctx, owner, "interfaceAppForMe", fm{"app": "identity"}), `"guide":`) {
		t.Fatal("an unconfigured guide was offered")
	}
	apps := discoveryRead(t, ctx, owner, "myApps", nil)
	for _, id := range []string{"campaigns", "deployables", "fleet", "identity", "branding", "interface", "pipelines", "wholesale", "email"} {
		if !strings.Contains(apps, `"id":"`+id+`"`) {
			t.Errorf("missing %s in %s", id, apps)
		}
	}
	if strings.Contains(apps, "commerce") {
		t.Fatal("sales app offered without business authority")
	}
	// A store's applications are listed only once a store is selected.
	named := kindNames(t, apps)
	for app, want := range map[string]string{"campaigns": "audience template sender journey", "deployables": "website", "fleet": "machine", "branding": "kit", "wholesale": "", "identity": "", "interface": "", "pipelines": "", "email": ""} {
		if named[app] != want {
			t.Errorf("myApps names the kinds of %s %q, want %q", app, named[app], want)
		}
	}
	sameObjects(t, ctx, owner, apps)
	// The owner's Identity answer holds the account tasks on a page of their
	// own, which myApps leaves to appForMe.
	if _, ok := pagesOf(t, discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": "identity"}))["myAccounts"]; !ok {
		t.Error("the owner's Identity answer has no page for the account tasks")
	}
	var catalogue struct{ Apps []discovery.Summary }
	if err := json.Unmarshal([]byte(apps), &catalogue); err != nil {
		t.Fatal(err)
	}
	for _, s := range catalogue.Apps {
		if s.ID == "identity" && slices.ContainsFunc(s.Pages, func(p discovery.PageName) bool { return p.ID == "myAccounts" || p.ID == "ownership" }) {
			t.Errorf("myApps named a page that only Identity's carried tasks decide: %v", s.Pages)
		}
	}
	scope := navigationScope(t, apps)
	if apps != discoveryRead(t, ctx, owner, "myApps", nil) {
		t.Fatal("unstable discovery")
	}
	for _, id := range []string{"commerce", "nonexistent"} {
		discoveryDenied(t, ctx, owner, "appForMe", map[string]any{"app": id})
	}
	discoveryDenied(t, ctx, owner, "myApps", map[string]any{"accountId": "other"})
	campaigns := discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": "campaigns"})
	for _, s := range []string{"audiences", "campaignSaveAudience", "confirmation", "archived", "revision"} {
		if !strings.Contains(campaigns, s) {
			t.Errorf("missing %s in %s", s, campaigns)
		}
	}
	for _, s := range []string{"campaignJourneySend", "createAudience", "campaignSubscribe", "campaignLinkKey", "emailSetConnection", "integration."} {
		if strings.Contains(campaigns, s) {
			t.Fatalf("unexpected %s", s)
		}
	}
	if strings.Contains(campaigns, "campaignSaveAudience.edit") || !strings.Contains(campaigns, `"recordType":"audience"`) {
		t.Error("account catalogue must describe the record selector without offering an edit")
	}
	if k := kindsOf(t, campaigns)["audience"]; k.List != "audiences.list" || !slices.Equal(k.Create, []string{"campaignSaveAudience.create"}) || k.Read != "" || k.Changes != nil || k.Facts != nil {
		t.Errorf("the audiences of the account catalogue are %+v", k)
	}
	target := map[string]any{"app": "campaigns", "recordId": "letters"}
	before := discoveryRead(t, ctx, owner, "appForMe", target)
	if navigationScope(t, before) != scope {
		t.Error("record selection changed scope")
	}
	if strings.Contains(before, "campaignSaveAudience.edit") {
		t.Fatal("offered missing record")
	}
	owner.mustRows(t, ctx, "campaignSaveAudience", call(t, "builtin campaignSaveAudience", map[string]any{"accountId": "self", "audienceId": "letters", "name": "Letters"}))
	after := discoveryRead(t, ctx, owner, "appForMe", target)
	if !strings.Contains(after, "audienceSubscriberCount") || !strings.Contains(after, "campaignSaveAudience.edit") || !strings.Contains(after, "audienceById.read") {
		t.Errorf("missing selected audience tasks")
	}
	if k := kindsOf(t, after)["audience"]; k.Read != "audienceById.read" || k.Title != "name" || len(k.States) != 1 || k.States[0].Field != "status" || !slices.Equal(k.Changes, []string{"campaignSaveAudience.edit"}) ||
		!slices.Equal(k.Facts, []string{"audienceRosterSize.size", "audienceSubscriberCount.subscribers"}) || k.Units["count"] != "people" {
		t.Errorf("the selected audience is %+v", k)
	}
	discoveryDenied(t, ctx, owner, "appForMe", map[string]any{"app": "identity", "recordId": "other"})
	fleet := discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": "fleet", "recordId": "missing"})
	if strings.Contains(fleet, "fleetRename") || !strings.Contains(fleet, "fleetMachines") {
		t.Fatal("machine availability did not respect target")
	}
	email := discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": "email"})
	if !strings.Contains(email, `"dedicated":true`) || strings.Contains(email, "accessKey") || strings.Contains(email, "emailSetConnection") {
		t.Error("unexpected connection settings disclosure")
	}
	for app, ops := range map[string][]string{
		"identity":  {"currentUser", "updateMyName", "passkeysForSelf", "authSessionsForSelf", "myAccounts"},
		"interface": {"interfaceAppearanceSet", "interfaceLookSet", "interfaceLookSnooze", "interfaceVersionList"},
		"campaigns": {"campaignSendingReadiness", "campaignSaveSender", "journeys"},
		"branding":  {"brandKitResolve", "brandOutputList"},
	} {
		got := discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": app})
		for _, op := range ops {
			if !strings.Contains(got, op) {
				t.Errorf("missing %s in %s", op, app)
			}
		}
	}
	screen := map[string]any{"app": "interface", "recordId": "identity/sign-in"}
	view := discoveryRead(t, ctx, owner, "appForMe", screen)
	if !strings.Contains(view, "interfaceVersionGenerate") || !strings.Contains(view, "interfaceDefaultSelect") || strings.Contains(view, "interfaceOwnChoiceClear") || !strings.Contains(view, `"value":"identity/sign-in"`) {
		t.Error("incorrect options for the selected screen")
	}
	discoveryDenied(t, ctx, owner, "appForMe", map[string]any{"app": "interface", "recordId": "unknown/screen"})
	discoveryDenied(t, ctx, owner, "appForMe", map[string]any{"app": "deployables", "recordId": "identity/sign-in"})
	// Every kind and page of every app holds to what this node installed.
	for _, problem := range discovery.CheckKinds(node.Engine()) {
		t.Error(problem)
	}
	for _, problem := range discovery.CheckPages(node.Engine()) {
		t.Error(problem)
	}
	gaps := discoveryRead(t, ctx, owner, "appDiscoveryGaps", nil)
	if !strings.Contains(gaps, "dedicated") || strings.Contains(gaps, "unreviewed") {
		t.Error("every operation needs a binding or an explicit exclusion")
	}
	var inventory struct {
		Gaps     []struct{ Domain, Operation, Reason, Audience, Via, Through, Boundary string }
		Reviewed []string
	}
	if err := json.Unmarshal([]byte(gaps), &inventory); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	// Count every registration in these domains once. The two intentions
	// behind campaignSaveAudience refer to the same registered operation.
	covered := map[string]bool{}
	domainCounts := map[string]int{}
	for _, op := range inventory.Reviewed {
		if covered[op] {
			t.Errorf("duplicate review for %s", op)
		}
		covered[op] = true
	}
	for _, op := range strings.Fields("templatesForAccount templateById campaignSaveTemplate fleetSettings brandKitList audienceById audiences campaignSaveAudience journeys senderIdentitiesForAccount commerceStatistics deployableDetails deployableInventory updateMyPreferences fleetMachines fleetRename deployableChange interfaceLookRead listPlatformRepositories applicationsForStore wholesaleSettingsById") {
		if !covered[op] {
			t.Errorf("initial binding lost for %s", op)
		}
	}
	t.Logf("Reviewed operations %d %v", len(inventory.Reviewed), inventory.Reviewed)
	for _, gap := range inventory.Gaps {
		switch gap.Reason {
		case "dedicated handler required", "restricted workflow":
			if gap.Boundary == "" || gap.Via == "protected settings" {
				t.Errorf("missing protected boundary %s", gap.Operation)
			}
		case "authorized projection":
			if gap.Through == "" || !covered[gap.Through] {
				t.Errorf("unbound projection %s", gap.Operation)
			}
		}
		counts[gap.Reason]++
		if gap.Reason == "unreviewed task" || gap.Via == "review required" {
			t.Errorf("unclassified %s", gap.Operation)
		}
		if gap.Audience == "" || gap.Via == "" {
			t.Errorf("missing audience or route for %s", gap.Operation)
		}
		if covered[gap.Operation] {
			t.Errorf("duplicate or rejected binding for %s", gap.Operation)
		}
		covered[gap.Operation] = true
		if gap.Domain == "" || gap.Operation == "" || gap.Reason == "" {
			t.Error("incomplete gap")
		}
	}
	// These domains all have a reviewed browser destination, dedicated
	// handler or a documented exclusion. Fail explicitly when another
	// operation becomes a direct offer without a reviewed destination.
	directoryOps := map[string]string{
		"branding":  "brandKitList brandKitResolve brandOutputList brandKitSelectDefault brandKitDelete",
		"identity":  "currentUser passkeysForSelf authSessionsForSelf authSessionsForSelfIncludingRevoked signInIdentitiesForSelf badgesForSelf patIdentitiesForSelf updateMyName updateMyPreferences clearMyAvatar",
		"interface": "interfaceLookRead interfaceLookSet interfaceLookSnooze interfaceAppearanceRead interfaceAppearanceSet interfaceVersionList interfaceVersionGenerate interfaceVersionVote interfaceOwnChoiceSet interfaceOwnChoiceClear interfaceDefaultSelect",
		"wholesale": "applicationsForStore wholesaleSettingsById",
		"pipelines": "listPlatformRepositories",
		"email":     "",
	}
	direct := map[string]string{}
	for d, names := range directoryOps {
		for _, name := range strings.Fields(names) {
			direct[name] = d
		}
	}
	offered := map[string]bool{}
	for _, name := range inventory.Reviewed {
		offered[name] = true
	}
	registered := 0
	for _, fn := range node.Engine().Functions().Snapshot() {
		domain, _, _ := strings.Cut(strings.TrimPrefix(fn.Origin, "unified:"), "/")
		switch domain {
		case "branding", "campaigns", "commerceapp", "deployables", "identity", "fleet", "interface", "pipelines", "wholesale", "email":
			if _, checked := directoryOps[domain]; checked && offered[fn.Name] {
				if direct[fn.Name] != domain {
					t.Errorf("unreviewed browser destination for %s", fn.Name)
				}
				delete(direct, fn.Name)
			}
			domainCounts[domain]++
			registered++
			if !covered[fn.Name] {
				t.Errorf("unaccounted operation %s", fn.Name)
			}
			delete(covered, fn.Name)
		}
	}
	if len(direct) != 0 {
		t.Errorf("missing signed-in bindings %v", direct)
	}
	if len(covered) != 0 || len(inventory.Reviewed)+len(inventory.Gaps) != registered || registered < 420 {
		t.Errorf("stale operation references %v", covered)
	}
	t.Logf("Inventory by domain %v", domainCounts)
	t.Logf("Excluded operation entries %d, grouped by reason %v", len(inventory.Gaps), counts)
	for _, reason := range []string{"storefront only", "automation only", "discovery infrastructure"} {
		if !strings.Contains(gaps, reason) {
			t.Errorf("missing gap reason %s", reason)
		}
	}
	for _, reason := range []string{"action-specific review required", "unverified adapter", "unregistered operation", "missing binding", "stale binding", "missing provider", "missing contract", "invalid record", "unsupported channel"} {
		if strings.Contains(gaps, reason) {
			t.Errorf("linked task failed validation: %s", reason)
		}
	}
	for id, operation := range map[string]string{"identity": "updateMyPreferences", "interface": "interfaceLookRead", "branding": "brandKitList", "pipelines": "listPlatformRepositories", "deployables": "deployableInventory"} {
		if !strings.Contains(discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": id}), operation) {
			t.Errorf("missing %s", operation)
		}
	}
	owner.mustRows(t, ctx, "groupMemberAdd", call(t, "builtin groupMemberAdd", map[string]any{"groupId": "acct-self", "userId": "viewer-one"}))
	viewer.signIn(t, ctx, identity, "member")
	viewer.connect(t, ctx, api)
	discoveryDenied(t, ctx, viewer, "appDiscoveryGaps", nil)
	for app, keys := range map[string]string{
		"identity":  "identity.sessions identity.passkeys identity.badges identity.personalTokens identity.activity identity.avatar identity.privacy identity.admission identity.invitations identity.directory identity.audit identity.revocation identity.groups identity.accounts identity.configuration identity.machines",
		"email":     "email.connection",
		"campaigns": "campaigns.journeyEditor campaigns.linkKeys campaigns.newsletter campaigns.migration !campaigns.templateHistory !campaigns.retry !campaigns.enrollments",
		"branding":  "branding.createKit !branding.assets !branding.editKit !branding.downloads",
		"fleet":     "fleet.pair !fleet.inference !fleet.share",
		"pipelines": "pipelines.credentials pipelines.registration",
		"interface": "interface.welcome !interface.preview",
	} {
		checkWorkflows(t, ctx, owner, fm{"app": app}, strings.Fields(keys)...)
	}
	checkWorkflows(t, ctx, viewer, fm{"app": "identity"}, strings.Fields("identity.sessions identity.passkeys identity.badges identity.personalTokens identity.activity !identity.admission !identity.invitations !identity.directory !identity.audit !identity.revocation !identity.groups !identity.accounts !identity.configuration !identity.machines")...)
	seen := discoveryRead(t, ctx, viewer, "myApps", nil)
	if strings.Contains(seen, `"id":"email"`) {
		t.Error("connection settings visible to viewer")
	}
	discoveryDenied(t, ctx, viewer, "appForMe", fm{"app": "email"})
	if strings.Contains(seen, `"id":"pipelines"`) {
		checkWorkflows(t, ctx, viewer, fm{"app": "pipelines"}, "!pipelines.credentials", "!pipelines.registration")
	} else {
		discoveryDenied(t, ctx, viewer, "appForMe", fm{"app": "pipelines"})
	}
	if strings.Contains(seen, `"id":"branding"`) {
		checkWorkflows(t, ctx, viewer, fm{"app": "branding"}, "!branding.createKit")
	} else {
		discoveryDenied(t, ctx, viewer, "appForMe", fm{"app": "branding"})
	}
	discoveryDenied(t, ctx, viewer, "appForMe", target)
	viewerScreen := discoveryRead(t, ctx, viewer, "appForMe", screen)
	if strings.Contains(viewerScreen, "interfaceDefaultSelect") || strings.Contains(viewerScreen, "interfaceVersionGenerate") || !strings.Contains(viewerScreen, "interfaceOwnChoiceSet") {
		t.Error("screen settings crossed roles")
	}
	identityTasks := discoveryRead(t, ctx, viewer, "appForMe", map[string]any{"app": "identity"})
	if len(kindsOf(t, identityTasks)) != 0 || len(kindsOf(t, viewerScreen)) != 0 {
		t.Error("settings were offered as objects")
	}
	// The viewer's catalogue names, for each app, exactly the kinds and
	// pages that app's own answer sends the viewer.
	sameObjects(t, ctx, viewer, seen)
	if !strings.Contains(identityTasks, "currentUser") || strings.Contains(identityTasks, "userById") || strings.Contains(identityTasks, "authSessionByTokenHash") || strings.Contains(identityTasks, "accountSwitch") {
		t.Error("viewer personal access or protected operations")
	}
	if strings.Contains(discoveryRead(t, ctx, viewer, "appForMe", map[string]any{"app": "interface"}), "interfaceAppearanceSet") {
		t.Error("viewer offered manager settings")
	}
	if strings.Contains(identityTasks, "identity.directory") || strings.Contains(identityTasks, "identity.admission") || !strings.Contains(identityTasks, "identity.sessions") {
		t.Error("viewer protected workflow boundaries")
	}
	if strings.Contains(identityTasks, `"operation":"ownership"`) {
		t.Fatal("viewer inherited owner controls")
	}
	if navigationScope(t, seen) == scope {
		t.Error("reused another session’s scope")
	}
	if seen == apps || strings.Contains(seen, "commerce") || strings.Contains(seen, "campaigns") {
		t.Fatal("inherited another person's catalogue")
	}

	// Only this disposable fixture changes from the original single owner
	// to a separate Instance Owner and a vacant organization role.
	me := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	actor := memql.BareShortId(me[0]["id"].(string))
	if err := node.Engine().StartOwnership(ctx, actor, ""); err != nil {
		t.Fatal(err)
	}
	owner.signIn(t, ctx, identity, "split")
	owner.connect(t, ctx, api)
	tech := discoveryRead(t, ctx, owner, "myApps", nil)
	if !strings.Contains(tech, `"id":"interface"`) || strings.Contains(tech, "campaigns") || strings.Contains(tech, "commerce") {
		t.Error("technical ownership crossed into business data")
	}
	identityArgs := map[string]any{"app": "identity"}
	setup := discoveryRead(t, ctx, owner, "appForMe", identityArgs)
	for _, intent := range []string{"assign", "claim", "defer"} {
		if !strings.Contains(setup, `"intent":"`+intent+`"`) {
			t.Errorf("missing setup choice %s", intent)
		}
	}
	if !strings.Contains(setup, `"ownerRoles":`) || !strings.Contains(setup, `"label":"Instance Owner"`) || !strings.Contains(setup, `"label":"Organization Owner"`) || !strings.Contains(setup, `"ownerRevision":"`) || !strings.Contains(setup, `"label":"Invite the Organization Owner"`) || !strings.Contains(setup, `"adapter":"ownerSettings"`) || strings.Contains(setup, "@") {
		t.Error("expected a private, versioned ownership plan from installed concepts")
	}
	if strings.Contains(setup, "transfer") {
		t.Error("misleading transfer during setup")
	}
	if _, err := node.Engine().Ownership(ctx, memql.OwnershipRequest{Actor: actor, Action: "claim"}); err != nil {
		t.Fatal(err)
	}
	owner.signIn(t, ctx, identity, "dual")
	owner.connect(t, ctx, api)
	dual := discoveryRead(t, ctx, owner, "appForMe", identityArgs)
	if strings.Contains(dual, `"intent":"assign"`) || !strings.Contains(dual, "ownership.organization.transfer") || !strings.Contains(dual, "ownership.instance.transfer") || !strings.Contains(dual, `"intent":"snooze"`) {
		t.Error("claims did not replace setup choices with both roles' settings")
	}
}

func TestDiscoverySwitchLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "switch"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	who := map[string]any{"app": "identity"}
	if strings.Contains(discoveryRead(t, ctx, owner, "appForMe", who), "accountSwitch") {
		t.Error("no other account")
	}
	owner.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", map[string]any{"accountId": "second", "name": "Second"}))
	target := map[string]any{"app": "campaigns", "recordId": "letters"}
	owner.mustRows(t, ctx, "campaignSaveAudience", call(t, "builtin campaignSaveAudience", map[string]any{"accountId": "self", "audienceId": "letters", "name": "Letters"}))
	light := map[string]any{"background": "#ffffff", "text": "#111111", "accent": "#004488", "onAccent": "#ffffff"}
	dark := map[string]any{"background": "#111111", "text": "#ffffff", "accent": "#bbddff", "onAccent": "#111111"}
	created := owner.mustRows(t, ctx, "brandKitCreate", call(t, "builtin brandKitCreate", map[string]any{"accountId": "self", "name": "Ocean", "light": light, "dark": dark}))[0]
	kit := map[string]any{"app": "branding", "recordId": memql.BareShortId(created["kitId"].(string))}
	checkWorkflows(t, ctx, owner, kit, "branding.editKit", "branding.assets", "branding.downloads")
	starter := owner.mustRows(t, ctx, "brandKitResolve", call(t, "builtin brandKitResolve", map[string]any{"accountId": "self"}))[0]
	defaultKit := discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": "branding", "recordId": memql.BareShortId(starter["kitId"].(string))})
	if strings.Contains(defaultKit, "brandKitDelete") || strings.Contains(defaultKit, "brandKitSelectDefault") {
		t.Error("default kit offered for removal or redundant selection")
	}
	if k := kindsOf(t, defaultKit)["kit"]; k.Read != "brandKitResolve.read" || k.Changes != nil || k.Final != nil {
		t.Errorf("the default kit is %+v", k)
	}
	choices := discoveryRead(t, ctx, owner, "appForMe", kit)
	if !strings.Contains(choices, "brandKitSelectDefault") || !strings.Contains(choices, "brandKitDelete") || !strings.Contains(choices, created["revision"].(string)) {
		t.Error("missing brand controls or stale kit revision")
	}
	if k := kindsOf(t, choices)["kit"]; k.Read != "brandKitResolve.read" || !slices.Equal(k.Changes, []string{"brandKitSelectDefault.default", "brandKitDelete.archive"}) || !slices.Equal(k.Final, []string{"brandKitDelete.archive"}) {
		t.Errorf("the selected kit is %+v", k)
	}
	sampleTemplate := fm{"app": "campaigns", "recordType": "template", "recordId": "letters"}
	owner.mustRows(t, ctx, "campaignSaveTemplate", call(t, "builtin campaignSaveTemplate", fm{"accountId": "self", "templateId": "letters", "name": "Primary only", "content": fm{"subject": "News", "textBody": "Test"}}))
	if discovered(t, ctx, owner, sampleTemplate)["campaignSaveTemplate.archive"].ID == "" {
		t.Error("missing template on primary")
	}
	if k := kindsOf(t, discoveryRead(t, ctx, owner, "appForMe", sampleTemplate))["template"]; k.Read != "templateById.read" || !slices.Contains(k.Changes, "campaignSaveTemplate.archive") || slices.Contains(k.Changes, "campaignSaveTemplate.restore") {
		t.Errorf("the selected draft template is %+v", k)
	}
	before := discoveryRead(t, ctx, owner, "myApps", nil)
	if !strings.Contains(discoveryRead(t, ctx, owner, "appForMe", who), "accountSwitch") {
		t.Error("missing switch for member of two accounts")
	}
	if !strings.Contains(discoveryRead(t, ctx, owner, "appForMe", target), "campaignSaveAudience.edit") {
		t.Error("primary record unavailable")
	}
	switchTo := func(account string) {
		t.Helper()
		owner.mustRows(t, ctx, "accountSwitch", call(t, "builtin accountSwitch", map[string]any{"accountId": account}))
		owner.connect(t, ctx, api)
		rows := owner.mustRows(t, ctx, "myAccounts", call(t, "builtin myAccounts", nil))
		if rows[0]["sessionAccountId"] != account {
			t.Fatalf("session did not switch to %s", account)
		}
	}
	switchTo("second")
	if strings.Contains(discoveryRead(t, ctx, owner, "myApps", nil), `"id":"branding"`) && strings.Contains(discoveryRead(t, ctx, owner, "appForMe", kit), "brandKitDelete") {
		t.Error("cross-account brand controls")
	}
	if strings.Contains(discoveryRead(t, ctx, owner, "appForMe", who), "identity.directory") {
		t.Error("cluster administration crossed account switch")
	}
	if navigationScope(t, before) == navigationScope(t, discoveryRead(t, ctx, owner, "myApps", nil)) {
		t.Error("reused scope after account switch")
	}
	if before == discoveryRead(t, ctx, owner, "myApps", nil) {
		t.Error("account change reused catalogue")
	}
	discoveryDenied(t, ctx, owner, "appDiscoveryGaps", nil)
	if strings.Contains(discoveryRead(t, ctx, owner, "appForMe", who), `"operation":"ownership"`) {
		t.Error("primary ownership leaked")
	}
	if strings.Contains(discoveryRead(t, ctx, owner, "myApps", nil), `"id":"campaigns"`) {
		if strings.Contains(discoveryRead(t, ctx, owner, "appForMe", target), "campaignSaveAudience.edit") {
			t.Error("edit leaked across account switch")
		}
		if view := discoveryRead(t, ctx, owner, "appForMe", sampleTemplate); strings.Contains(view, "campaignSaveTemplate") || strings.Contains(view, "templateById.read") || strings.Contains(view, "campaigns.templateHistory") {
			t.Error("template access survived an account change")
		}
		if rows := owner.mustRows(t, ctx, "templatesForAccount", call(t, "query templatesForAccount", fm{"accountId": "second"})); len(rows) != 0 {
			t.Error("foreign account template picker")
		}
	} else {
		discoveryDenied(t, ctx, owner, "appForMe", target)
	}
	switchTo("self")
	if !strings.Contains(discoveryRead(t, ctx, owner, "appForMe", target), "campaignSaveAudience.edit") {
		t.Error("primary record not recovered")
	}
}
