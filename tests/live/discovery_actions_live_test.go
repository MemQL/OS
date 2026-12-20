//go:build live

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/OS/discovery"
)

func discovered(t *testing.T, ctx context.Context, who *livePerson, target map[string]any) map[string]discovery.Task {
	t.Helper()
	var a discovery.Answer
	raw := discoveryRead(t, ctx, who, "appForMe", target)
	if err := json.Unmarshal([]byte(raw), &a); err != nil || a.App == nil {
		t.Fatal("missing application", err)
	}
	out := map[string]discovery.Task{}
	for _, task := range a.App.Tasks {
		if _, ok := out[task.ID]; ok {
			t.Fatalf("duplicate task %s", task.ID)
		}
		out[task.ID] = task
	}
	return out
}

func TestDiscoveryActionsLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "action discovery"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	t.Setenv("MEMQL_FLEET", "on")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	developer := enrol(t, ctx, identity, owner, "developer")
	developer.connect(t, ctx, api)
	owner.mustRows(t, ctx, "groupMemberAdd", call(t, "builtin groupMemberAdd", fm{"groupId": "acct-self", "userId": "developer-one"}))
	developer.signIn(t, ctx, identity, "member")
	developer.connect(t, ctx, api)
	fleet := fm{"app": "fleet"}
	settings := discovered(t, ctx, owner, fleet)
	for intent, key := range map[string]string{"read": "", "models": "models", "limits": "limits"} {
		task := settings["fleetSettings."+intent]
		if task.Channel != "adapter" || task.Confirm != (key != "") || key == "" && len(task.Inputs) != 0 || key != "" && (len(task.Inputs) != 1 || task.Inputs[0].Name != key || task.Inputs[0].Source != "adapter" || !task.Inputs[0].Required) {
			t.Errorf("bad %s contract", intent)
		}
	}
	if strings.Contains(discoveryRead(t, ctx, developer, "appForMe", fleet), "fleetSettings") {
		t.Error("developer offered settings")
	}
	for _, a := range []fm{nil, {"models": fm{"small": []any{"canary-model"}}}, {"limits": fm{"perPerson": 4}}} {
		if _, err := developer.queries.ExecuteNamed(ctx, "fleetSettings", call(t, "builtin fleetSettings", a)); err == nil {
			t.Error("unauthorized settings call")
		}
		owner.mustRows(t, ctx, "fleetSettings", call(t, "builtin fleetSettings", a))
	}
	snapshot := fmt.Sprint(owner.mustRows(t, ctx, "fleetSettings", call(t, "builtin fleetSettings", nil))[0]["settings"])
	if !strings.Contains(snapshot, "perPerson:4") || !strings.Contains(snapshot, "canary-model") {
		t.Error("one settings edit replaced another")
	}
	if strings.Contains(discoveryRead(t, ctx, owner, "appForMe", fleet), "canary-model") {
		t.Error("settings content disclosed")
	}
	if _, err := owner.queries.ExecuteNamed(ctx, "fleetSettings", call(t, "builtin fleetSettings", fm{"limits": fm{"models": fm{}}})); err == nil {
		t.Error("model assignments smuggled through limits")
	}
	const op = "campaignSaveTemplate"
	base := fm{"app": "campaigns"}
	selected := fm{"app": "campaigns", "recordType": "template", "recordId": "sample"}
	if d := discovered(t, ctx, owner, base); d[op+".create"].ID == "" || d["templatesForAccount.list"].ID == "" || d[op+".publish"].ID != "" {
		t.Error("template picker or create")
	}
	assertActions := func(rev string, expected ...string) {
		t.Helper()
		history := "campaigns.templateHistory"
		if rev == "" {
			history = "!" + history
		}
		checkWorkflows(t, ctx, owner, selected, history, "!campaigns.enrollments", "!campaigns.retry")
		tasks := discovered(t, ctx, owner, selected)
		data, _ := json.Marshal(tasks)
		if strings.Contains(string(data), "BODY-CANARY") {
			t.Fatal("template body disclosed")
		}
		want := map[string]bool{}
		for _, id := range expected {
			want[id] = true
		}
		for _, task := range tasks {
			if task.Operation != op {
				continue
			}
			if !want[task.Intent] || task.Channel != "adapter" || !task.Confirm {
				t.Errorf("unexpected action %s", task.ID)
			}
			delete(want, task.Intent)
			values := map[string]any{}
			for _, field := range task.Inputs {
				if field.Source == "fixed" {
					values[field.Name] = field.Value
				}
				if field.Name == "content" && field.Source != "adapter" {
					t.Error("raw content input")
				}
			}
			if values["action"] != task.Intent || values["expectedRevision"] != rev {
				t.Errorf("stale or unfixed %s", task.ID)
			}
		}
		if len(want) != 0 {
			t.Errorf("missing %v", want)
		}
	}
	args := func(action, rev string) fm {
		return fm{"templateId": "sample", "accountId": "self", "name": "Fixture", "action": action, "expectedRevision": rev, "content": fm{"subject": "News", "textBody": "BODY-CANARY"}}
	}
	assertActions("")
	apply := func(a fm) string {
		t.Helper()
		if _, err := developer.queries.ExecuteNamed(ctx, op, call(t, "builtin "+op, a)); err == nil {
			t.Fatal("developer could write template")
		}
		rows := owner.mustRows(t, ctx, op, call(t, "builtin "+op, a))
		return rows[0]["revision"].(string)
	}
	// Grants and their removal must take effect on the open session,
	// independently of membership. Exercise each write path separately.
	grant := func(resource string) func() {
		t.Helper()
		g := owner.mustRows(t, ctx, "grantSet", call(t, "builtin grantSet", fm{"subjectKind": "user", "subjectId": "developer-one", "verb": "execute", "resourceType": resource, "effect": "allow"}))[0]
		if g["ok"] != true {
			t.Fatalf("could not grant %s", resource)
		}
		return func() {
			t.Helper()
			if owner.mustRows(t, ctx, "grantRevoke", call(t, "builtin grantRevoke", fm{"grantId": g["grantId"]}))[0]["ok"] != true {
				t.Fatal("revoke failed")
			}
		}
	}
	scope := func() string { return navigationScope(t, discoveryRead(t, ctx, developer, "myApps", nil)) }
	prior := scope()
	watch := fm{"operation": "templatesForAccount", "scope": prior}
	const changes = "interfaceChanges"
	if navigationScope(t, discoveryRead(t, ctx, developer, changes, watch)) != prior {
		t.Fatal("wrong feed scope")
	}
	undo := grant("app:fleet/manage")
	allowed := scope()
	discoveryDenied(t, ctx, developer, changes, watch)
	discoveryDenied(t, ctx, owner, changes, watch)
	if prior == allowed {
		t.Error("grant did not invalidate navigation")
	}
	granted := discovered(t, ctx, developer, fleet)
	for _, id := range []string{"read", "models", "limits"} {
		if granted["fleetSettings."+id].ID == "" {
			t.Errorf("granted %s missing", id)
		}
	}
	developer.mustRows(t, ctx, "fleetSettings", call(t, "builtin fleetSettings", fm{"limits": fm{"perPerson": 5}}))
	undo()
	if scope() == allowed {
		t.Error("revoked navigation scope remained valid")
	}
	if strings.Contains(discoveryRead(t, ctx, developer, "appForMe", fleet), "fleetSettings") {
		t.Error("revoked settings still offered")
	}
	if _, err := developer.queries.ExecuteNamed(ctx, "fleetSettings", call(t, "builtin fleetSettings", nil)); err == nil {
		t.Fatal("revoked settings still readable")
	}
	undo = grant("app:campaigns/manage")
	local := args("save", "")
	local["templateId"] = "delegated"
	if discovered(t, ctx, developer, base)[op+".create"].ID == "" {
		t.Error("granted template creation missing")
	}
	rev := developer.mustRows(t, ctx, op, call(t, "builtin "+op, local))[0]["revision"]
	inspect := fm{"app": "campaigns", "recordType": "template", "recordId": "delegated"}
	if discovered(t, ctx, developer, inspect)[op+".archive"].ID == "" {
		t.Error("granted template archive missing")
	}
	undo()
	if strings.Contains(discoveryRead(t, ctx, developer, "appForMe", inspect), op) {
		t.Error("template actions survived revocation")
	}
	local["action"] = "archive"
	local["expectedRevision"] = rev
	if _, err := developer.queries.ExecuteNamed(ctx, op, call(t, "builtin "+op, local)); err == nil {
		t.Fatal("revoked template still writable")
	}
	first := apply(args("save", ""))
	assertActions(first, "save", "publish", "archive", "classify")
	if strings.Contains(discoveryRead(t, ctx, developer, "appForMe", selected), op) {
		t.Error("developer offered write")
	}
	if rows := owner.mustRows(t, ctx, "templatesForAccount", call(t, "query templatesForAccount", fm{"accountId": "self"})); len(rows) != 2 || strings.Contains(fmt.Sprint(rows), "BODY-CANARY") {
		t.Error("template picker not scoped to summaries")
	}
	published := apply(args("publish", first))
	assertActions(published, "save", "archive", "classify")
	if _, err := owner.queries.ExecuteNamed(ctx, op, call(t, "builtin "+op, args("archive", first))); err == nil {
		t.Error("stale archive accepted")
	}
	archived := apply(args("archive", published))
	assertActions(archived, "restore", "classify")
	restored := apply(args("restore", archived))
	classify := args("classify", restored)
	classify["purpose"] = "transactional"
	changed := apply(classify)
	assertActions(changed, "save", "publish", "archive", "classify")
	bad := args("save", changed)
	bad["content"] = fm{"subject": "News", "textBody": "{{unsubscribeUrl}}"}
	blocked := apply(bad)
	assertActions(blocked, "save", "archive", "classify")
	bad["action"] = "publish"
	bad["expectedRevision"] = blocked
	if _, err := owner.queries.ExecuteNamed(ctx, op, call(t, "builtin "+op, bad)); err == nil {
		t.Error("unpublishable template accepted")
	}
	watch["scope"] = scope()
	discoveryRead(t, ctx, developer, changes, watch)
	owner.mustRows(t, ctx, "groupMemberRemove", call(t, "builtin groupMemberRemove", fm{"groupId": "acct-self", "userId": "developer-one"}))
	discoveryDenied(t, ctx, developer, changes, watch)
	discoveryDenied(t, ctx, developer, "appForMe", selected)
	discoveryDenied(t, ctx, developer, "appForMe", fleet)
}

// Compare the actual section planner with the action and the revision
// offered to the same signed-in person, without trusting UI labels.
func checkProjection(t *testing.T, ctx context.Context, p *livePerson, scope fm, revision any, expected ...string) {
	t.Helper()
	sel := fm{"app": "deployables", "recordId": scope["siteId"], "section": scope["section"]}
	if v := scope["selection"]; v != nil {
		sel["selection"] = v
	}
	tasks := discovered(t, ctx, p, sel)
	for _, op := range expected {
		task := tasks["deployableChange."+op]
		fixed := map[string]any{}
		for _, v := range task.Inputs {
			if v.Source == "fixed" {
				fixed[v.Name] = v.Value
			}
		}
		if !task.Confirm || fixed["revision"] != revision || fixed["operation"] != op || fixed["section"] != scope["section"] || fixed["selection"] != sel["selection"] {
			t.Errorf("unmatched %s action %s", scope["section"], op)
		}
	}
}

// Workflow references are opaque. A caller may navigate to a reviewed
// handler but cannot use this response to construct a credential request.
func checkWorkflows(t *testing.T, ctx context.Context, who *livePerson, target fm, want ...string) {
	t.Helper()
	var result struct {
		App struct{ Workflows []map[string]any }
	}
	if err := json.Unmarshal([]byte(discoveryRead(t, ctx, who, "appForMe", target)), &result); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, entry := range result.App.Workflows {
		id, _ := entry["id"].(string)
		title, _ := entry["title"].(string)
		if len(entry) != 2 || title == "" || id == "" || seen[id] {
			t.Fatal("invalid protected entry")
		}
		seen[id] = true
	}
	for _, id := range want {
		key, deny := strings.CutPrefix(id, "!")
		if seen[key] == deny {
			t.Errorf("incorrect protected entry %s", id)
		}
	}
}
