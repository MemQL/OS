//go:build live

package live

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/Engine/component/memql"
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

func TestAppDiscoveryLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "discovery"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", "")
	t.Setenv("MEMQL_FLEET", "on")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	node, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	viewer := enrol(t, ctx, identity, owner, "viewer")
	viewer.connect(t, ctx, api)
	apps := discoveryRead(t, ctx, owner, "myApps", nil)
	for _, id := range []string{"campaigns", "deployables", "fleet", "identity", "branding", "interface", "pipelines", "wholesale", "email"} {
		if !strings.Contains(apps, `"id":"`+id+`"`) {
			t.Errorf("missing %s in %s", id, apps)
		}
	}
	if strings.Contains(apps, "commerce") {
		t.Fatal("sales app offered without business authority")
	}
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
	if strings.Contains(before, "campaignSaveAudience.edit") {
		t.Fatal("offered missing record")
	}
	owner.mustRows(t, ctx, "campaignSaveAudience", call(t, "builtin campaignSaveAudience", map[string]any{"accountId": "self", "audienceId": "letters", "name": "Letters"}))
	after := discoveryRead(t, ctx, owner, "appForMe", target)
	if !strings.Contains(after, "campaignSaveAudience.edit") || !strings.Contains(after, "audienceById.read") {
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
	gaps := discoveryRead(t, ctx, owner, "appDiscoveryGaps", nil)
	if !strings.Contains(gaps, "dedicated") || !strings.Contains(gaps, "unreviewed") {
		t.Fatal("missing exclusions")
	}
	var inventory struct {
		Gaps []struct{ Domain, Operation, Reason string }
	}
	if err := json.Unmarshal([]byte(gaps), &inventory); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	// Count every registration in these domains once. The two intentions
	// behind campaignSaveAudience refer to the same registered operation.
	covered := map[string]bool{}
	for _, op := range strings.Fields("brandKitList audienceById audiences campaignSaveAudience journeys senderIdentitiesForAccount commerceStatistics deployableDetails deployableInventory updateMyPreferences fleetMachines fleetRename interfaceLookRead listPlatformRepositories applicationsForStore wholesaleSettingsById") {
		covered[op] = true
	}
	domainCounts := map[string]int{}
	for _, gap := range inventory.Gaps {
		counts[gap.Reason]++
		if covered[gap.Operation] {
			t.Errorf("duplicate or rejected binding for %s", gap.Operation)
		}
		covered[gap.Operation] = true
		if gap.Domain == "" || gap.Operation == "" || gap.Reason == "" {
			t.Error("incomplete gap")
		}
	}
	for _, fn := range node.Engine().Functions().Snapshot() {
		domain, _, _ := strings.Cut(strings.TrimPrefix(fn.Origin, "unified:"), "/")
		switch domain {
		case "branding", "campaigns", "commerceapp", "deployables", "identity", "fleet", "interface", "pipelines", "wholesale", "email":
			domainCounts[domain]++
			if !covered[fn.Name] {
				t.Errorf("unaccounted operation %s", fn.Name)
			}
			delete(covered, fn.Name)
		}
	}
	if len(covered) != 0 {
		t.Errorf("stale operation references %v", covered)
	}
	t.Logf("Inventory by domain %v", domainCounts)
	t.Logf("Excluded operation entries %d, grouped by reason %v", len(inventory.Gaps), counts)
	for _, reason := range []string{"storefront only", "automation only", "action-specific review required", "discovery infrastructure"} {
		if !strings.Contains(gaps, reason) {
			t.Errorf("missing gap reason %s", reason)
		}
	}
	for _, reason := range []string{"unregistered operation", "missing binding", "stale binding", "missing provider", "missing contract", "invalid record", "unsupported channel"} {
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
	seen := discoveryRead(t, ctx, viewer, "myApps", nil)
	discoveryDenied(t, ctx, viewer, "appForMe", target)
	identityTasks := discoveryRead(t, ctx, viewer, "appForMe", map[string]any{"app": "identity"})
	if strings.Contains(identityTasks, `"operation":"ownership"`) {
		t.Fatal("viewer inherited owner controls")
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
	identityArgs := map[string]any{"app": "identity"}
	setup := discoveryRead(t, ctx, owner, "appForMe", identityArgs)
	for _, intent := range []string{"assign", "claim", "defer"} {
		if !strings.Contains(setup, `"intent":"`+intent+`"`) {
			t.Errorf("missing setup choice %s", intent)
		}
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
