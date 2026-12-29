package pipelines

import (
	"context"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestPlacementFenceUnderPackageLock(t *testing.T) {
	discoverytest.BothWays(t, testPlacementFenceUnderPackageLock)
}

func testPlacementFenceUnderPackageLock(t *testing.T) {
	const id = "v1:deployables:package:docs"
	const actor = "v1:identity:user:person"
	when := time.Now().UTC()
	ctx := auth.ContextWithClaims(context.Background(), map[string]any{"sub": actor})
	ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: actor, Role: auth.RoleOwner})
	row := map[string]any{"id": id, "createdAt": when, "ownerUserId": actor, "status": "active", "autoDeploy": false,
		"accountId": accountConcept + ":client", "sourceKind": "repo", "repoUrl": "https://github.com/example/docs"}
	checked := ContextWithPlacementReview(ctx, id, when)
	if !placementCurrent(checked, row) {
		t.Fatal("missing placement review")
	}
	for k, v := range map[string]any{"id": "other", "createdAt": when.Add(time.Second), "ownerUserId": "other", "status": "archived", "autoDeploy": true} {
		if k == "ownerUserId" && auth.PlacesDecide() {
			continue // whoever added it, the permission is all it takes
		}
		old := row[k]
		row[k] = v
		if placementCurrent(checked, row) {
			t.Fatal("stale review", k)
		}
		if !placementCurrent(ctx, row) {
			t.Fatal("unrelated deployment blocked")
		}
		row[k] = old
	}
}

// What a repository holds is placed by whoever looks after it, to whom the page offers it: whoever
// added it and the Instance Owner, and for one of the platform whoever connected it.
func TestWhoPlacesWhatARepositoryHolds(t *testing.T) {
	discoverytest.RolesDecide(t)
	const adder, other = userConcept + ":adder", userConcept + ":other"
	when := time.Now().UTC()
	for _, c := range []struct {
		repository, person, connectedBy string
		role                            auth.Role
		places                          bool
	}{
		{"example/docs", adder, "", auth.RoleDeveloper, true},
		{"example/docs", adder, other, auth.RoleDeveloper, true},
		{"example/docs", other, other, auth.RoleDeveloper, false},
		{"example/docs", other, "", auth.RoleOwner, true},
		{"MemQL/OS", adder, "", auth.RoleDeveloper, true},
		{"MemQL/OS", adder, other, auth.RoleDeveloper, false},
		{"MemQL/OS", other, other, auth.RoleDeveloper, true},
		{"MemQL/OS", other, "", auth.RoleOwner, false},
	} {
		row := map[string]any{"id": packageConcept + ":docs", "createdAt": when, "ownerUserId": adder, "connectedBy": c.connectedBy, "status": "active", "autoDeploy": false,
			"accountId": accountConcept + ":self", "sourceKind": "repo", "repoUrl": "https://github.com/" + c.repository}
		ctx := auth.ContextWithClaims(t.Context(), map[string]any{"sub": c.person})
		ctx = auth.ContextWithAccess(ctx, &auth.AccessContext{UserId: c.person, Role: c.role})
		if got := placementCurrent(ContextWithPlacementReview(ctx, packageConcept+":docs", when), row); got != c.places {
			t.Errorf("%s as %s places what %s holds, connected by %q: %v", c.person, c.role, c.repository, c.connectedBy, got)
		}
	}
}
