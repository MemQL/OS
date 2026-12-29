package deployables

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestDirectWriteCannotForgeAPreviouslyConfirmedRun(t *testing.T) {
	w := &memql.GuardedWrite{Concept: "v1:deployables:packageDeployment", Supplied: map[string]any{"status": "succeeded"}}
	if err := guardDeployment(context.Background(), w); err == nil {
		t.Fatal("a direct write forged a confirmed plan")
	}
}

func TestChangingCredentialSourceRequiresItsOwner(t *testing.T) {
	before := map[string]any{"ownerUserId": "v1:core:user:owner", "credentialId": "secret", "repoUrl": "https://github.com/example/one"}
	after := map[string]any{"ownerUserId": "v1:core:user:owner", "credentialId": "secret", "repoUrl": "https://github.com/example/two"}
	if err := authorizeCredentialSource(auth.ContextWithUserActor(context.Background(), "another"), before, after); err == nil {
		t.Fatal("another actor changed a credential's repository")
	}
	if err := authorizeCredentialSource(auth.ContextWithUserActor(context.Background(), "owner"), before, after); err != nil {
		t.Fatal(err)
	}
}

// Whoever added a source and the Instance Owner change where it points, and neither with somebody
// else's connection. Whose connection it is read with changes that alone, for another of theirs.
// That the new one is their own is asked where the source is read with it.
func TestASourceThatSomebodyElseConnectedIsNotTakenElsewhere(t *testing.T) {
	discoverytest.RolesDecide(t)
	const adder, reader = "v1:identity:user:adder", "v1:identity:user:reader"
	for _, c := range []struct {
		who     string
		role    auth.Role
		ended   string
		changes map[string]any
		allowed bool
	}{
		{adder, auth.RoleDeveloper, "", map[string]any{"repoRef": "other"}, false},
		{adder, auth.RoleDeveloper, "", map[string]any{"repoRef": "other", "credentialId": "new"}, true},
		{adder, auth.RoleDeveloper, "", map[string]any{"credentialId": ""}, true},
		{reader, auth.RoleDeveloper, "", map[string]any{"repoRef": "other"}, false},
		{reader, auth.RoleDeveloper, "", map[string]any{"repoRef": "other", "credentialId": "new"}, false},
		{reader, auth.RoleDeveloper, "", map[string]any{"credentialId": "new"}, true},
		{"boss", auth.RoleDeveloper, "", map[string]any{"credentialId": "new"}, false},
		{reader, auth.RoleDeveloper, "revoked", map[string]any{"credentialId": "new"}, true},
		{"boss", auth.RoleOwner, "", map[string]any{"repoUrl": "https://github.com/example/two"}, false},
		{"boss", auth.RoleOwner, "", map[string]any{"repoUrl": "https://github.com/example/two", "credentialId": "new"}, true},
		{"boss", auth.RoleDeveloper, "revoked", map[string]any{"credentialId": "new"}, true},
		{"boss", auth.RoleDeveloper, "revoked", map[string]any{"credentialId": "new", "repoRef": "other"}, false},
		{"boss", auth.RoleDeveloper, "", map[string]any{"status": "archived"}, true},
	} {
		before := map[string]any{"ownerUserId": adder, "connectedBy": reader, "credentialId": "saved", "connectionEnded": c.ended, "repoUrl": "https://github.com/example/one", "status": "active"}
		after := maps.Clone(before)
		maps.Copy(after, c.changes)
		ctx := auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: c.who, Role: c.role})
		if err := authorizeCredentialSource(ctx, before, after); (err == nil) != c.allowed {
			t.Errorf("%s as %s, ended %q, changes %v: %v", c.who, c.role, c.ended, c.changes, err)
		}
	}
}

// Whoever looks after a repository turns its automatic builds on and off: whoever added it and the
// Instance Owner, and for one of the platform whoever connected it too. That nobody but them has the
// access at GitHub is asked where the source is written (pipelines.CheckSourceWrite).
func TestWhoTurnsAutomaticBuildsOnAndOff(t *testing.T) {
	discoverytest.RolesDecide(t)
	const adder, reader = "v1:identity:user:adder", "v1:identity:user:reader"
	for _, c := range []struct {
		who, repository string
		role            auth.Role
		allowed         bool
	}{
		{adder, "example/one", auth.RoleDeveloper, true},
		{"boss", "example/one", auth.RoleOwner, true},
		{reader, "example/one", auth.RoleDeveloper, false},
		{"boss", "example/one", auth.RoleDeveloper, false},
		{reader, "MemQL/OS", auth.RoleDeveloper, true},
		{"boss", "MemQL/OS", auth.RoleDeveloper, false},
	} {
		for _, on := range []bool{true, false} {
			before := map[string]any{"ownerUserId": adder, "connectedBy": reader, "credentialId": "saved", "repoUrl": "https://github.com/" + c.repository, "status": "active", "autoDeploy": !on}
			after := maps.Clone(before)
			after["autoDeploy"], after["autoDeployChangedAt"] = on, "2026-12-08T09:00:00Z"
			ctx := auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: c.who, Role: c.role})
			if err := authorizeCredentialSource(ctx, before, after); (err == nil) != c.allowed {
				t.Errorf("%s as %s, automatic builds of %s on %v: %v", c.who, c.role, c.repository, on, err)
			}
		}
	}
}

// What the server finds out about a source and its connection is not for a person to change, whoever
// they are. The row that a test can hand in is empty, so each of the fields is taken away here.
func TestWhatTheServerFindsOutIsNotForAPersonToChange(t *testing.T) {
	discoverytest.BothWays(t, testWhatTheServerFindsOutIsNotForAPersonToChange)
}

func testWhatTheServerFindsOutIsNotForAPersonToChange(t *testing.T) {
	for _, field := range []string{"deployedVersion", "latestKnownVersion", "updateAvailable", "declares", "name", "connectedBy", "connectionEnded", "connectionEndedAt", "connectionToldAt"} {
		for who, role := range map[string]auth.Role{"adder": auth.RoleDeveloper, "boss": auth.RoleOwner} {
			ctx := auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: who, Role: role})
			err := guardPackage(ctx, &memql.GuardedWrite{Concept: "v1:deployables:package", Prior: map[string]any{field: "found out"}})
			if !errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), "server-written") {
				t.Errorf("%s changes %s: %v", who, field, err)
			}
		}
	}
}
