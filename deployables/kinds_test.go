package deployables

import (
	"context"
	"slices"
	"testing"
)

// A website's details copy its site's status unchanged, so the kind's state
// is the site's own. The release section, the only place a website's status
// is changed here, changes it through the kind's pause and resume alone, and
// each leaves a value the kind declares.
func TestTheWebsiteKindFollowsTheSiteStatus(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Setenv("MEMQL_DOMAIN", "apps.example")
	if len(objectKinds) != 1 || len(objectKinds[0].States) != 1 {
		t.Fatal("Deployables declares no website with a state")
	}
	k := objectKinds[0]
	const account = "v1:accounts:account:self"
	site := map[string]any{"id": "v1:deployables:site:web", "accountId": account, "kind": "static", "hostname": "web.apps.example", "createdAt": "2026-10-08T16:00:00Z", "bundleRef": "blob://sites/web/v2/"}
	r := inventoryReader{can: func(part string) bool { return part == partPrefix+"publish" }, read: func(_ context.Context, name string, _ map[string]any) ([]map[string]any, error) {
		switch name {
		case "siteById":
			return []map[string]any{site}, nil
		case "customDomainsForSite":
			return nil, nil
		}
		t.Fatalf("unexpected read %s", name)
		return nil, nil
	}}
	var declared []any
	for _, v := range k.States[0].Values {
		declared = append(declared, v.Value)
	}
	changed := map[string]bool{}
	for _, status := range declared {
		site["status"] = status
		details, err := r.one(context.Background(), account, "web", "")
		if err != nil || details[k.States[0].Field] != status || details[k.Title] != site["hostname"] {
			t.Fatalf("a %s website's details read %v: %v", status, details, err)
		}
		page, err := r.section(context.Background(), account, map[string]any{"siteId": "web", "section": "release"})
		if err != nil {
			t.Fatal(err)
		}
		for key, cmd := range page.changes {
			if cmd.name != "mutation updateSiteStatus" {
				continue
			}
			id := "deployableChange." + key
			changed[id] = true
			if !slices.Contains(k.Changes, id) {
				t.Errorf("%s changes a %s website's status, and the kind does not name it", key, status)
			}
			if !slices.Contains(declared, cmd.fields["status"]) {
				t.Errorf("%s leaves a %s website %v, which the kind does not declare", key, status, cmd.fields["status"])
			}
		}
	}
	for _, id := range k.Changes {
		if !changed[id] {
			t.Errorf("the kind names %s, which changes no website's status", id)
		}
	}
}
