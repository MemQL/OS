package main

import (
	"context"
	"slices"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/internal/goeson"
)

// The Owner and a Manager are told of what stands still as far as they can read it elsewhere, by the
// rule of its kind: nothing of a client's or of a client's person, and of nobody's the Owner alone.
func TestWhatWaitsIsWhatTheyCanRead(t *testing.T) {
	const kind, somebody = "v1:deployables:package", "v1:identity:user:"
	var rows []discoverytest.Row
	var things []goeson.Still
	for id, of := range map[string][2]string{"ours": {"mo", "self"}, "a-managers": {discoverytest.Person, "self"}, "a-clients": {"", "theirs"}, "a-clients-persons": {"cleo", "theirs"}, "nobodys": {}} {
		fields := map[string]any{"name": id, "sourceKind": "repo", "status": "active"}
		if of[0] != "" {
			fields["ownerUserId"] = somebody + of[0]
		}
		if of[1] != "" {
			fields["accountId"] = "v1:accounts:account:" + of[1]
		}
		rows = append(rows, discoverytest.Row{Kind: kind, ID: id, Fields: fields})
		things = append(things, goeson.Still{Person: "mo", Concept: kind, GoesOn: memql.GoesOn{Kind: goeson.Connection, ID: id}})
	}
	rows = append(rows, discoverytest.Row{Kind: "v1:accounts:account", ID: "theirs", Fields: map[string]any{"name": "Theirs", "status": "active", "ownerUserId": somebody + "cleo"}},
		discoverytest.Row{Kind: "v1:identity:group", ID: "acct-theirs", Fields: map[string]any{"name": "Theirs", "kind": "account", "accountId": "theirs", "status": "active"}})
	for role, want := range map[auth.Role][]string{auth.RoleOwner: {"a-managers", "nobodys", "ours"}, auth.RoleAdmin: {"a-managers", "ours"}} {
		e := discoverytest.Instance(t, role, false, "", rows...)
		ask := func(ctx context.Context, statement string) ([]map[string]any, error) {
			got, err := e.Execute(ctx, statement)
			if err != nil {
				return nil, err
			}
			return memql.MaterializeRows(got), nil
		}
		got, err := goeson.Readable(discoverytest.CallIn(role, "self", nil), ask, slices.Clone(things))
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, one := range got {
			ids = append(ids, one.ID)
		}
		if slices.Sort(ids); !slices.Equal(ids, want) {
			t.Errorf("%s is told of %q, want %q", role, ids, want)
		}
	}
}
