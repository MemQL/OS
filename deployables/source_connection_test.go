package deployables

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestGeneratedSourceConnection(t *testing.T) {
	discoverytest.RolesDecide(t)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const pkg = "v1:deployables:package:project"
	const account = "v1:accounts:account:self"
	const user = "v1:identity:user:owner"
	const at = "2026-12-08T09:00:00Z"
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": user})
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: user, Role: auth.RoleOwner})
	site := map[string]any{"id": "v1:deployables:site:web", "kind": "static", "status": "live", "hostname": "web.example", "packageId": pkg, "accountId": account, "createdAt": at}
	source := map[string]any{"id": pkg, "sourceKind": "repo", "status": "active", "ownerUserId": user, "accountId": account, "createdAt": at, "repoUrl": "https://github.com/example/project", "repoRef": "main", "credentialId": "private-a", "autoDeploy": true}
	connection := func(id, label string) map[string]any {
		return map[string]any{"id": registrationCredential + ":" + id, "host": "github.com", "ownerUserId": user, "status": "active", "label": label, "createdAt": at, "fingerprint": "private-field", "encryptedValue": "private-field"}
	}
	first, second := connection("private-a", "Primary"), connection("private-b", "Backup")
	options := []map[string]any{first, second}
	var runs []map[string]any
	grants := map[string]bool{partPrefix + "deploy": true, "app:pipelines/repositories": true}
	r := inventoryReader{pipelineReader: true, sourceWriter: true, canRead: true, can: func(key string) bool { return grants[key] }, read: func(ctx context.Context, name string, args map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{site}, nil
		case "packageById":
			return []map[string]any{source}, nil
		case "customDomainsForSite":
			return nil, nil
		case "packageDeployments":
			return runs, nil
		case "sourceRegistrationConnections":
			if !auth.OriginFromContext(ctx).IsInternal() || len(args) > 0 {
				t.Fatal("connection lookup not scoped to actor")
			}
			return options, nil
		}
		t.Fatal("unexpected read", name)
		return nil, nil
	}}
	read := func() (*operationPage, error) {
		return r.section(ctx, account, map[string]any{"siteId": "web", "section": "sourceConnection"})
	}
	details, err := r.one(ctx, account, "web", "")
	if err != nil || !strings.Contains(fmt.Sprint(details["sections"]), "sourceConnection") {
		t.Fatal("owner missing connection section", err)
	}
	current := func() *operationPage {
		t.Helper()
		v, err := read()
		if err != nil {
			t.Fatal("connection review refused", err)
		}
		raw, _ := json.Marshal(v)
		for _, s := range []string{user, "private-", "credentialId", "encryptedValue", "fingerprint", "https://"} {
			if strings.Contains(string(raw), s) {
				t.Fatal("connection detail leaked", s)
			}
		}
		return v
	}
	has := func(v *operationPage, k string) bool { _, ok := v.changes[k]; return ok }
	v := current()
	if !has(v, "checkConnection") || has(v, "setConnection.1") || !has(v, "setConnection.0") || !has(v, "setConnection.2") || !strings.Contains(fmt.Sprint(v.Facts), "Primary") || !strings.Contains(fmt.Sprint(v.Records), "Backup") {
		t.Fatal("owner choices")
	}
	unplaced := &operationPage{changes: map[string]operation{}}
	parts, err := populateConnection(ctx, &r, unplaced, source)
	if err != nil || len(parts) == 0 || unplaced.changes["setConnection.2"].id != pkg || v.changes["setConnection.2"].id != site["id"] {
		t.Fatal("the connection review must witness the package or its selected website")
	}
	r.sourceWriter = false
	if page := current(); len(page.Records) != 1 || !has(page, "checkConnection") {
		t.Fatal("switching a connection requires data update access")
	}
	r.sourceWriter = true
	r.canRead = false
	if _, err := read(); err == nil {
		t.Fatal("missing read access")
	}
	r.canRead = true
	for _, k := range []string{"entry", "field", "edits"} {
		if _, err := v.apply(ctx, map[string]any{"operation": "setConnection.2", "revision": v.Revision, k: "forged"}, nil); err == nil {
			t.Fatal("accepted unreviewed field", k)
		}
	}
	for _, test := range []struct {
		row   map[string]any
		key   string
		value any
	}{
		{second, "id", registrationCredential + ":private-new"}, {second, "label", "New"}, {source, "credentialId", "private-c"}, {source, "repoRef", "new"}, {site, "createdAt", "2026-12-09T09:00:00Z"}, {source, "autoDeploy", false},
	} {
		old := test.row[test.key]
		test.row[test.key] = test.value
		if current().Revision == v.Revision {
			t.Fatal("stale connection review", test.key)
		}
		test.row[test.key] = old
	}
	options = options[1:]
	if page := current(); has(page, "checkConnection") || !has(page, "setConnection.1") || !strings.Contains(fmt.Sprint(page.Facts), "Unavailable") {
		t.Fatal("missing connection recovery")
	}
	options = nil
	if page := current(); !strings.Contains(fmt.Sprint(page.Facts), "os-deploy credential") {
		t.Fatal("missing setup guidance")
	}
	source["credentialId"] = ""
	if page := current(); !has(page, "checkConnection") || has(page, "setConnection.0") {
		t.Fatal("public checks")
	}
	options = []map[string]any{first, second}
	source["repoUrl"] = "https://github.com/MemQL/OS"
	source["credentialId"] = "private-a"
	if has(current(), "setConnection.0") {
		t.Fatal("platform repository offered anonymous access")
	}
	runs = []map[string]any{{"status": "running", "packageId": pkg, "accountId": account}}
	if has(current(), "setConnection.2") {
		t.Fatal("replacement offered during active build")
	}
	runs = nil
	t.Setenv("MEMQL_GENERATED_CHANGES", "")
	if len(current().Records) > 0 {
		t.Fatal("actions exposed with changes off")
	}
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	for key := range grants {
		grants[key] = false
		if _, err := read(); err == nil {
			t.Fatal("missing authority", key)
		}
		grants[key] = true
	}
	for _, test := range []struct {
		row   map[string]any
		key   string
		value any
	}{
		{site, "status", "archived"}, {source, "accountId", "other"}, {first, "ownerUserId", "other"}, {second, "status", "revoked"},
	} {
		old := test.row[test.key]
		test.row[test.key] = test.value
		if _, err := read(); err == nil {
			t.Fatal("unsafe connection read", test.key)
		}
		test.row[test.key] = old
	}
}

// Whoever may connect a repository that somebody else connected is offered connections of their own
// alone. The page says that the one in use is somebody else's, and not whose or what it is called.
// While it works the Instance Owner may change it, and once it has ended a Developer too, who reads
// why and since when. Afterwards the page is about their own, and whoever added the repository reads
// that it is somebody else's.
func TestTheConnectionOfSomebodyElse(t *testing.T) {
	discoverytest.RolesDecide(t)
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const pkg, account, at = "v1:deployables:package:project", "v1:accounts:account:self", "2026-12-08T09:00:00Z"
	const adder, other = "v1:identity:user:adder", "v1:identity:user:other"
	source := map[string]any{"id": pkg, "sourceKind": "repo", "status": "active", "ownerUserId": adder, "accountId": account, "createdAt": at,
		"repoUrl": "https://github.com/example/project", "repoRef": "main", "credentialId": registrationCredential + ":private-a", "autoDeploy": true}
	saved := map[string]map[string]any{}
	for person, c := range map[string][2]string{adder: {"private-a", "Primary"}, other: {"private-b", "Backup"}} {
		saved[person] = map[string]any{"id": registrationCredential + ":" + c[0], "host": "github.com", "ownerUserId": person, "status": "active", "label": c[1], "createdAt": at}
	}
	site := map[string]any{"id": "v1:deployables:site:web", "kind": "static", "status": "live", "hostname": "web.example", "packageId": pkg, "accountId": account, "createdAt": at}
	// page is what somebody is shown: its facts, and what it offers. Neither is empty for a page that
	// they may open.
	page := func(person string, role auth.Role) (facts, offers string) {
		t.Helper()
		ctx := auth.ContextWithClaims(t.Context(), map[string]any{"sub": person})
		ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: person, Role: role})
		r := inventoryReader{pipelineReader: true, sourceWriter: true, canRead: true, can: func(string) bool { return true }, read: func(_ context.Context, name string, _ map[string]any) ([]map[string]any, error) {
			return map[string][]map[string]any{"siteById": {site}, "packageById": {source}, "sourceRegistrationConnections": {saved[person]}}[name], nil
		}}
		v, err := r.section(ctx, account, map[string]any{"siteId": "web", "section": "sourceConnection"})
		if err != nil {
			return "", ""
		}
		raw, _ := json.Marshal(v)
		for _, private := range []string{adder, other, "private-"} {
			if strings.Contains(string(raw), private) {
				t.Errorf("the page for %s shows %s: %s", person, private, raw)
			}
		}
		return fmt.Sprint(v.Facts), strings.Join(slices.Sorted(maps.Keys(v.changes)), " ")
	}
	const theirOwn = "setConnection.0 setConnection.1"
	if facts, offers := page(other, auth.RoleOwner); offers != theirOwn || !strings.Contains(facts, "Somebody else's") || strings.Contains(facts, "Primary") || strings.Contains(facts, "Ended") {
		t.Errorf("the Instance Owner reads %q and is offered %q", facts, offers)
	}
	if facts, offers := page(other, auth.RoleDeveloper); facts != "" {
		t.Errorf("a Developer changes a connection that works: %q, %q", facts, offers)
	}
	source["connectionEnded"], source["connectionEndedAt"] = "person", "2026-12-08T08:00:00Z"
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper} {
		facts, offers := page(other, role)
		if offers != theirOwn || !strings.Contains(facts, "no longer has a technical role") || !strings.Contains(facts, "2026-12-08T08:00:00Z") || strings.Contains(facts, "Primary") {
			t.Errorf("the %s reads %q and is offered %q", role, facts, offers)
		}
	}
	source["connectedBy"], source["credentialId"], source["connectionEnded"], source["connectionEndedAt"] = other, saved[other]["id"], "", ""
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper} {
		if facts, offers := page(other, role); offers != "checkConnection setConnection.0" || !strings.Contains(facts, "Backup") {
			t.Errorf("the %s who connected it reads %q and is offered %q", role, facts, offers)
		}
	}
	if facts, offers := page(adder, auth.RoleDeveloper); offers != theirOwn || !strings.Contains(facts, "Somebody else's") || strings.Contains(facts, "Backup") {
		t.Errorf("whoever added it reads %q and is offered %q", facts, offers)
	}
}
