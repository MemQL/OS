//go:build live

package live

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	identitystore "github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/Engine/sdk/go/client"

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
	apps := discoveryRead(t, ctx, owner, "myApps", nil)
	for _, id := range []string{"campaigns", "deployables", "fleet", "identity", "cluster", "branding", "pipelines", "wholesale", "work", "email"} {
		if !strings.Contains(apps, `"id":"`+id+`"`) {
			t.Errorf("missing %s in %s", id, apps)
		}
	}
	if strings.Contains(apps, "commerce") {
		t.Fatal("sales app offered without business authority")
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
	discoveryDenied(t, ctx, owner, "appForMe", map[string]any{"app": "deployables", "recordId": "identity/sign-in"})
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
	for _, op := range strings.Fields("templatesForAccount templateById campaignSaveTemplate fleetSettings brandKitList audienceById audiences campaignSaveAudience journeys senderIdentitiesForAccount commerceStatistics deployableDetails deployableInventory updateMyPreferences fleetMachines fleetRename deployableChange listPlatformRepositories applicationsForStore wholesaleSettingsById") {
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
		case "branding", "campaigns", "cluster", "commerceapp", "deployables", "identity", "fleet", "pipelines", "wholesale", "work", "email":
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
	if len(covered) != 0 || len(inventory.Reviewed)+len(inventory.Gaps) != registered || registered < 418 {
		t.Errorf("stale operation references %v", covered)
	}
	t.Logf("Inventory by domain %v", domainCounts)
	t.Logf("Excluded operation entries %d, grouped by reason %v", len(inventory.Gaps), counts)
	for _, reason := range []string{"storefront only", "automation only"} {
		if !strings.Contains(gaps, reason) {
			t.Errorf("missing gap reason %s", reason)
		}
	}
	for _, reason := range []string{"action-specific review required", "unverified adapter", "unregistered operation", "missing binding", "stale binding", "missing provider", "missing contract", "invalid record", "unsupported channel"} {
		if strings.Contains(gaps, reason) {
			t.Errorf("linked task failed validation: %s", reason)
		}
	}
	for id, operation := range map[string]string{"identity": "updateMyPreferences", "branding": "brandKitList", "pipelines": "listPlatformRepositories", "deployables": "deployableInventory"} {
		if !strings.Contains(discoveryRead(t, ctx, owner, "appForMe", map[string]any{"app": id}), operation) {
			t.Errorf("missing %s", operation)
		}
	}
	owner.mustRows(t, ctx, "groupMemberAdd", call(t, "builtin groupMemberAdd", map[string]any{"groupId": "acct-self", "userId": "viewer-one"}))
	viewer.signIn(t, ctx, identity, "member")
	viewer.connect(t, ctx, api)
	discoveryDenied(t, ctx, viewer, "appDiscoveryGaps", nil)
	for app, keys := range map[string]string{
		"email":     "email.connection",
		"campaigns": "campaigns.journeyEditor campaigns.linkKeys campaigns.newsletter campaigns.migration !campaigns.templateHistory !campaigns.retry !campaigns.enrollments",
		"branding":  "branding.createKit !branding.assets !branding.editKit !branding.downloads",
		"fleet":     "fleet.pair !fleet.inference !fleet.share",
		"pipelines": "pipelines.credentials pipelines.registration",
	} {
		checkWorkflows(t, ctx, owner, fm{"app": app}, strings.Fields(keys)...)
	}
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
	identityTasks := discoveryRead(t, ctx, viewer, "appForMe", map[string]any{"app": "identity"})
	if !strings.Contains(identityTasks, "currentUser") || strings.Contains(identityTasks, "userById") || strings.Contains(identityTasks, "authSessionByTokenHash") || strings.Contains(identityTasks, "accountSwitch") {
		t.Error("viewer personal access or protected operations")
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
	if strings.Contains(tech, "campaigns") || strings.Contains(tech, "commerce") {
		t.Error("technical ownership crossed into business data")
	}
	if !strings.Contains(tech, `"id":"identity"`) {
		t.Error("the Instance Owner is offered no personal settings")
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
	choices := discoveryRead(t, ctx, owner, "appForMe", kit)
	if !strings.Contains(choices, "brandKitSelectDefault") || !strings.Contains(choices, "brandKitDelete") || !strings.Contains(choices, created["revision"].(string)) {
		t.Error("missing brand controls or stale kit revision")
	}
	sampleTemplate := fm{"app": "campaigns", "recordType": "template", "recordId": "letters"}
	owner.mustRows(t, ctx, "campaignSaveTemplate", call(t, "builtin campaignSaveTemplate", fm{"accountId": "self", "templateId": "letters", "name": "Primary only", "content": fm{"subject": "News", "textBody": "Test"}}))
	if discovered(t, ctx, owner, sampleTemplate)["campaignSaveTemplate.archive"].ID == "" {
		t.Error("missing template on primary")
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
	if shown := identityEntries(t, ctx, owner); shown != "sessions passkeys badges personalTokens activity avatar privacy accounts" {
		t.Errorf("in a client's account the owner is shown %q", shown)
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

// identityEntries reads which entries of Identity a person is shown.
func identityEntries(t *testing.T, ctx context.Context, p *livePerson) string {
	t.Helper()
	var answer struct {
		App struct{ Workflows []map[string]string }
	}
	mustJSON(t, []byte(discoveryRead(t, ctx, p, "appForMe", fm{"app": "identity"})), &answer)
	var ids []string
	for _, entry := range answer.App.Workflows {
		if len(entry) != 2 || entry["title"] == "" {
			t.Fatal("an entry is its id and its title")
		}
		ids = append(ids, strings.TrimPrefix(entry["id"], "identity."))
	}
	return strings.Join(ids, " ")
}

// TestIdentityStepsLive takes every step that an entry of Identity names, as a
// signed-in person of each role, as some with a role that the instance made for
// itself, as a visitor to a client's account and as an owner without a place in
// the instance's own. An entry is shown to whom all its steps are open, and to
// nobody else. A client's account shows what is a person's own.
func TestIdentityStepsLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "identity steps"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	t.Setenv("MEMQL_IDENTITY_OAUTH_DCR_ENABLED", "true")
	node, signIn, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+signIn)
	apiNode, apiHTTP, api := startSourceTestNode(t, ctx, "bff")

	owner := claimOwner(t, ctx, signIn)
	owner.connect(t, ctx, api)
	owner.id = memql.BareShortId(owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))[0]["id"].(string))
	people := map[string]*livePerson{"owner": owner}
	for _, role := range []string{"developer", "admin", "user", "viewer"} {
		people[role] = enrol(t, ctx, signIn, owner, role)
		people[role].id = role + "-one"
	}
	// Both are above an administrator, and each has a rank of its own, because two
	// roles cannot share one. A registrar has every right that an entry asks for,
	// and a steward may not make people or groups.
	steward := []string{"read app:interface", "read data", "create data", "read principal", "update principal", "create admission"}
	for role, has := range map[string]struct {
		rank   int
		rights []string
	}{"steward": {250, steward}, "registrar": {260, append(slices.Clone(steward), "create principal", "create group")}} {
		var held []fm
		for _, right := range has.rights {
			verb, resource, _ := strings.Cut(right, " ")
			held = append(held, fm{"verb": verb, "resource": resource})
		}
		if made := owner.mustRows(t, ctx, "roleCreate", call(t, "builtin roleCreate", fm{"slug": role, "name": role, "rank": has.rank, "grants": held}))[0]; made["ok"] != true {
			t.Fatalf("a role of the instance's own: %v", made["code"])
		}
	}
	// A node takes up a new role a moment after it is written.
	for _, engine := range []*memql.MemQLEngine{node.Engine(), apiNode.Engine()} {
		if err := engine.ReloadCapabilityCatalog(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for name, role := range map[string]string{"steward": "steward", "registrar": "registrar", "manager": "registrar", "visitor": "user"} {
		people[name] = enrolAs(t, ctx, signIn, owner, name+"-one", role)
		people[name].id = name + "-one"
	}
	giveRole(t, ctx, owner, "user-one", "member")
	giveRole(t, ctx, owner, "viewer-one", "viewer")
	owner.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", fm{"accountId": "second", "name": "Second"}))
	access := owner.mustRows(t, ctx, "accountAccess", call(t, "builtin accountAccess", fm{"accountId": "second"}))[0]
	owner.mustRows(t, ctx, "accountAccessUpdate", call(t, "builtin accountAccessUpdate", fm{"accountId": "second", "operation": "apps", "apps": []string{"app:interface"}, "revision": access["revision"]}))
	giveRoleIn(t, ctx, owner, "second", "visitor-one", "viewer")
	giveRoleIn(t, ctx, owner, "second", "manager-one", "admin")
	for name, p := range people {
		p.signIn(t, ctx, signIn, name)
		p.connect(t, ctx, api)
	}
	visitor := people["visitor"]
	visitor.mustRows(t, ctx, "accountSwitch", call(t, "builtin accountSwitch", fm{"accountId": "second"}))
	visitor.connect(t, ctx, api)

	// A list that has nothing in it reads like a closed one, so there is
	// something in each. A machine has a credential, and a client registered
	// itself.
	store, server := &identitystore.Store{Engine: node.Engine()}, identitystore.ContextWithSystemCredentialActor(ctx)
	if err := store.CreateNodeTokenIdentity(server, "machine-one", owner.id, "machine-one", "bff", strings.Repeat("0", 64), owner.id, "", "", ""); err != nil {
		t.Fatal(err)
	}
	var registered struct {
		ID string `json:"client_id"`
	}
	status, body := post(t, signIn, owner.passkey.origin, "/register", "", fm{"client_name": "Helper", "redirect_uris": []string{"https://assistant.example/callback"}})
	if mustJSON(t, body, &registered); status/100 != 2 || registered.ID == "" {
		t.Fatalf("a client's registration: %d", status)
	}

	const (
		everything = "sessions passkeys badges personalTokens activity avatar privacy admission invitations enrolmentLinks directory audit revocation groups accounts configuration authoredAutomations machines signInClients"
		theirOwn   = "sessions passkeys badges personalTokens activity avatar privacy accounts"
		instance   = "sessions passkeys badges personalTokens activity avatar privacy admission invitations enrolmentLinks directory revocation groups accounts configuration machines signInClients"
	)
	for _, person := range []struct{ name, want string }{
		{"owner", everything},
		{"developer", instance},
		{"admin", instance},
		{"user", theirOwn},
		{"viewer", "sessions passkeys badges activity privacy"},
		// The instance's own account counts both of its roles as a viewer's, so they
		// bring somebody only into an account that they manage.
		{"steward", "sessions passkeys badges personalTokens activity avatar privacy enrolmentLinks revocation groups accounts machines"},
		{"registrar", strings.Replace(instance, "admission invitations ", "", 1)},
		{"manager", instance},
		{"visitor", theirOwn},
		{"owner without a place in the instance's account", strings.Replace(everything, "groups ", "", 1)},
	} {
		role, want := person.name, person.want
		t.Run(role, func(t *testing.T) {
			p, invitedTo := people[role], "self"
			if p == nil {
				// The last, because it changes who the owner is to the instance.
				// They see the invitations to an account they are in.
				if err := node.Engine().StartOwnership(ctx, owner.id, ""); err != nil {
					t.Fatal(err)
				}
				owner.signIn(t, ctx, signIn, "apart")
				owner.connect(t, ctx, api)
				p, role, invitedTo = owner, "apart", "second"
			}
			if shown := identityEntries(t, ctx, p); shown != want {
				t.Errorf("the catalogue shows %q, want %q", shown, want)
			}
			ask := func(who *livePerson, message *memqlv1.MemqlClientMessage) *memqlv1.MemqlServerMessage {
				t.Helper()
				reply, err := who.conn.Dispatcher().SendAndWait(ctx, message)
				if err != nil {
					t.Fatal(err)
				}
				return reply
			}
			administer := func(who *livePerson, request *memqlv1.IdentityAdminMsg) *memqlv1.IdentityAdminResult {
				t.Helper()
				return ask(who, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{IdentityAdmin: request}}).GetIdentityAdminResult()
			}
			newBadge := func(who *livePerson, badge string) *memqlv1.CreateBadgeResult {
				t.Helper()
				return ask(who, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_CreateBadge{CreateBadge: &memqlv1.CreateBadgeMsg{BadgeId: badge, Label: "Front desk"}}}).GetCreateBadgeResult()
			}

			// Somebody for this person to look after: a user who has a badge, a
			// token, a session and a deletion under way, and for whom the owner
			// has a link and an invitation open. Somebody else waits for access.
			guest := "guest-" + role
			g := enrolAs(t, ctx, signIn, owner, guest, "user")
			g.connect(t, ctx, api)
			g.mustRows(t, ctx, "createPATIdentity", call(t, "mutation createPATIdentity", fm{"identityId": guest + "-token", "userId": guest, "label": "Laptop", "keyHash": strings.Repeat("0", 64)}))
			g.mustRows(t, ctx, "scheduleMyAccountDeletion", call(t, "mutation scheduleMyAccountDeletion", nil))
			made := newBadge(g, guest).GetSuccess() &&
				administer(owner, &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_IssueEnrolmentLink{IssueEnrolmentLink: &memqlv1.IssueEnrolmentLinkRequest{UserId: guest}}}).GetOk() &&
				administer(owner, &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_IssueUserInvitation{IssueUserInvitation: &memqlv1.IssueUserInvitationRequest{Email: guest + "-friend@example.test", Role: "viewer", AccountId: invitedTo}}}).GetOk()
			if !made {
				t.Fatal("no badge, link or invitation of the guest's")
			}
			for _, request := range []string{"request-" + role, "welcome-" + role} {
				if err := store.CreateAccessRequest(server, request, request+"@example.test", "Waiting", "", 0, "", "", ""); err != nil {
					t.Fatal(err)
				}
			}
			link := owner.mustRows(t, ctx, "pendingEnrolmentLinks", call(t, "query pendingEnrolmentLinks", nil))[0]["id"].(string)
			invitation := owner.mustRows(t, ctx, "pendingUserInvitations", call(t, "query pendingUserInvitations", nil))[0]["id"].(string)

			// The steps that are no operation a person names: a page of the
			// sign-in service or a message of their stream.
			refused := map[string][]string{}
			take := func(entry, step string, done bool) {
				if !done {
					refused[entry] = append(refused[entry], step)
				}
			}
			second := &livePerson{passkey: p.passkey, handle: p.handle}
			second.signIn(t, ctx, signIn, "second")
			form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {second.refresh}, "client_id": {liveClient}}
			request, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+signIn+"/oauth/token", strings.NewReader(form.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if status, _ := send(t, p.passkey.origin, request); status != http.StatusOK {
				t.Fatalf("the refresh of a session: %d", status)
			}
			take("sessions", "end one", ask(p, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_RevokeSession{RevokeSession: &memqlv1.RevokeSessionMsg{SessionId: connectionClaims(t, second.token).ID}}}).GetRevokeSessionResult().GetSuccess())
			added, _ := (&livePerson{passkey: newPasskey(t, p.passkey.origin)}).register(t, signIn, "Bearer "+p.token)
			take("passkeys", "add one", added == http.StatusOK)
			badge := newBadge(p, "badge-"+role)
			take("badges", "register one", badge.GetSuccess())
			take("badges", "end it", ask(p, &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_RevokeBadge{RevokeBadge: &memqlv1.RevokeBadgeMsg{IdentityId: badge.GetIdentityId()}}}).GetRevokeBadgeResult().GetSuccess())

			for _, step := range []struct {
				entry, operation string
				args             fm
			}{
				{"personalTokens", "mutation createPATIdentity", fm{"identityId": "token-" + role, "userId": p.id, "label": "Laptop", "keyHash": strings.Repeat("0", 64)}},
				{"personalTokens", "mutation revokePATIdentity", fm{"identityId": "token-" + role}},
				{"activity", "query authActivityForSelf", nil},
				{"avatar", "mutation setMyAvatar", fm{"avatar": "data:image/png;base64,iVBORw0KGgo="}},
				{"privacy", "mutation scheduleMyAccountDeletion", nil},
				{"privacy", "mutation cancelMyScheduledDeletion", nil},
				{"admission", "query pendingAccessRequests", nil},
				{"admission", "query accessRequestById", fm{"requestId": "request-" + role}},
				{"invitations", "query pendingUserInvitations", nil},
				{"invitations", "query invitationById", fm{"invitationId": invitation}},
				{"enrolmentLinks", "query pendingEnrolmentLinks", nil},
				{"directory", "mutation createUser", fm{"userId": "made-by-" + role, "displayName": "Made", "primaryEmail": "made-by-" + role + "@example.test", "role": "viewer"}},
				{"directory", "query searchUsers", fm{"search": guest}},
				{"directory", "query userById", fm{"userId": guest}},
				{"directory", "query userCount", nil},
				{"directory", "query userDisplayById", fm{"userId": guest}},
				{"directory", "builtin setUserDisplayName", fm{"userId": guest, "displayName": "Guest"}},
				{"audit", "query auditEventsBrowse", nil},
				{"audit", "query auditEventsByActor", fm{"userId": owner.id}},
				{"audit", "query auditEventsByTarget", fm{"targetId": guest}},
				{"audit", "query recentAuditEvents", nil},
				{"audit", "query recentAuthActivity", nil},
				{"revocation", "query sessionsForSubjectAdmin", fm{"subject": guest}},
				{"revocation", "builtin revokeUserSession", fm{"sessionId": connectionClaims(t, g.token).ID}},
				{"revocation", "query badgeIdentitiesForUser", fm{"userId": guest}},
				{"revocation", "query patIdentitiesForUser", fm{"userId": guest}},
				{"revocation", "query patIdentityById", fm{"identityId": guest + "-token"}},
				{"revocation", "builtin cancelUserDeletion", fm{"userId": guest}},
				{"groups", "query groupsAll", nil},
				{"groups", "query groupsBrowse", nil},
				{"groups", "query groupById", fm{"groupId": "acct-self"}},
				{"groups", "query groupsForUser", fm{"userId": "user-one"}},
				{"groups", "query groupsForAccount", fm{"accountId": "self"}},
				{"groups", "query membersOfGroup", fm{"groupId": "acct-self"}},
				{"accounts", "mutation createAccount", fm{"accountId": "customer-" + role, "name": "Customer"}},
				{"accounts", "query accounts", nil},
				{"accounts", "query accountById", fm{"accountId": "customer-" + role}},
				{"accounts", "mutation updateAccount", fm{"accountId": "customer-" + role, "name": "Customer Two"}},
				{"accounts", "mutation archiveAccount", fm{"accountId": "customer-" + role}},
				{"configuration", "query clusterSettingsCurrent", nil},
				{"authoredAutomations", "mutation setAuthoredAutomationsEnabled", fm{"enabled": false}},
				{"machines", "query nodeTokenIdentitiesAdmin", nil},
				{"signInClients", "query registeredOAuthClients", nil},
			} {
				kind, name, _ := strings.Cut(step.operation, " ")
				result, err := p.queries.ExecuteNamed(ctx, name, call(t, step.operation, step.args))
				var refusal *client.QueryError
				switch {
				case err == nil:
					take(step.entry, name+" finds nothing", kind != "query" || len(result.Rows()) > 0)
				case !errors.As(err, &refusal):
					t.Fatal(name, err)
				case p == owner && name == "scheduleMyAccountDeletion" && refusal.ProtocolCode == memql.CodeLastOwner:
					// The step is theirs. The only owner is told to hand the
					// ownership over first.
				default:
					take(step.entry, name+" "+refusal.Code+" "+refusal.ProtocolCode, false)
				}
			}
			// Over HTTP, the API's other way in, whether to leave is as much their own
			// to say.
			for _, name := range []string{"scheduleMyAccountDeletion", "cancelMyScheduledDeletion"} {
				var answer struct {
					Errors []struct{ Metadata struct{ Code string } }
				}
				status, body := apiCall(t, ctx, apiHTTP, p.token, call(t, "mutation "+name, nil))
				mustJSON(t, body, &answer)
				told := p == owner && name == "scheduleMyAccountDeletion" && len(answer.Errors) == 1 && answer.Errors[0].Metadata.Code == memql.CodeLastOwner
				take("privacy", name+" over HTTP", status == http.StatusOK && (len(answer.Errors) == 0 || told))
			}
			// An invitation names the account it is into, and so does an approval,
			// which sends one. The step is theirs when there is one they may name.
			into := func(request func(account string) *memqlv1.IdentityAdminMsg) bool {
				return slices.ContainsFunc([]string{"self", "second"}, func(account string) bool { return administer(p, request(account)).GetOk() })
			}
			take("admission", "turn one down", administer(p, &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_ReviewAccessRequest{ReviewAccessRequest: &memqlv1.ReviewAccessRequestRequest{RequestId: "request-" + role, Decision: "reject", Note: "Not now"}}}).GetOk())
			take("admission", "approve one", into(func(account string) *memqlv1.IdentityAdminMsg {
				return &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_ReviewAccessRequest{ReviewAccessRequest: &memqlv1.ReviewAccessRequestRequest{RequestId: "welcome-" + role, Decision: "approve", Role: "viewer", AccountId: account}}}
			}))
			take("invitations", "invite somebody", into(func(account string) *memqlv1.IdentityAdminMsg {
				return &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_IssueUserInvitation{IssueUserInvitation: &memqlv1.IssueUserInvitationRequest{Email: "invited-by-" + role + "@example.test", Role: "viewer", AccountId: account}}}
			}))
			take("invitations", "revoke an invitation", administer(p, &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_RevokeUserInvitation{RevokeUserInvitation: &memqlv1.RevokeUserInvitationRequest{InvitationId: invitation}}}).GetOk())
			take("enrolmentLinks", "issue a link", administer(p, &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_IssueEnrolmentLink{IssueEnrolmentLink: &memqlv1.IssueEnrolmentLinkRequest{UserId: guest}}}).GetOk())
			take("enrolmentLinks", "revoke a link", administer(p, &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_RevokeEnrolmentLink{RevokeEnrolmentLink: &memqlv1.RevokeEnrolmentLinkRequest{EnrolmentTokenId: link}}}).GetOk())
			take("signInClients", "set its origins", administer(p, &memqlv1.IdentityAdminMsg{Request: &memqlv1.IdentityAdminMsg_SetOauthClientCorsOrigins{SetOauthClientCorsOrigins: &memqlv1.SetOAuthClientCorsOriginsRequest{ClientId: registered.ID, Origins: []string{"https://assistant.example"}}}}).GetOk())

			entries := everything
			if p == visitor {
				entries = theirOwn
			}
			for _, entry := range strings.Fields(entries) {
				if shown := slices.Contains(strings.Fields(want), entry); shown != (len(refused[entry]) == 0) {
					t.Errorf("%s: shown is %t, and the steps refused are %q", entry, shown, refused[entry])
				}
			}
		})
	}
}
