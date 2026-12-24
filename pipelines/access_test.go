package pipelines_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	_ "github.com/MemQL/OS/deployables"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/pipelines"
)

// Before a source's connection is replaced or its pipeline is queued, what the
// person may do is read once more, and the source and its website too. When a read
// fails there, or the time runs out, nothing is written. They are not told that it
// was not theirs to do, or that something has changed.
func TestNoSourceIsRefusedForWhatWasNotRead(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const source, site = "v1:deployables:package:shop", "v1:deployables:site:shop"
	for _, role := range []auth.Role{auth.RoleOwner, auth.RoleDeveloper} {
		for _, id := range []string{"self", discoverytest.Client} {
			account := "v1:accounts:account:" + id
			e := discoverytest.Instance(t, role, false, "",
				discoverytest.Row{Kind: "v1:deployables:package", ID: "shop", Fields: map[string]any{
					"accountId": account, "name": "shop", "sourceKind": "repo", "repoUrl": "https://github.com/example/shop", "repoRef": "main",
					"status": "active", "ownerUserId": "v1:identity:user:" + discoverytest.Person}},
				discoverytest.Row{Kind: "v1:deployables:site", ID: "shop", Fields: map[string]any{
					"accountId": account, "packageId": source, "hostname": "shop.example.test", "kind": "static", "status": "live"}})
			call := discoverytest.CallIn(role, id, nil)
			checks, gone, err := pipelines.Rechecks(call, e, discoverytest.Person, source, site)
			if err != nil {
				t.Fatal(err)
			}
			for what, check := range checks {
				discoverytest.NeverRefused(t, fmt.Sprintf("%s in %s for its %s", what, id, role), call, check)
			}
			if err := gone(call); !errors.Is(err, memql.ErrRowVersionChanged) {
				t.Errorf("a pipeline in %s for its %s, whose website is gone: %v", id, role, err)
			}
		}
	}
}
