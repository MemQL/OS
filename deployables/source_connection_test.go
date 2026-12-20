package deployables

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
)

func TestGeneratedSourceConnection(t *testing.T) {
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
		{site, "status", "archived"}, {source, "ownerUserId", "other"}, {source, "accountId", "other"}, {first, "ownerUserId", "other"}, {second, "status", "revoked"},
	} {
		old := test.row[test.key]
		test.row[test.key] = test.value
		if _, err := read(); err == nil {
			t.Fatal("unsafe connection read", test.key)
		}
		test.row[test.key] = old
	}
}
