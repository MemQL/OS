package pipelines

import (
	"context"
	"errors"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"maps"
	"testing"
)

func TestCheckedRegistrationOnlyAppliesToTheSameWrite(t *testing.T) {
	source := registrationSource{packageID: "v1:deployables:package:one", accountID: "v1:accounts:account:self", credentialID: "v1:pipelines:sourceCredential:one", repo: githubRepo{"example", "project"}, ref: "main"}
	caller, reader := "v1:identity:user:owner", "v1:identity:user:reader"
	ctx := withCheckedRegistration(context.Background(), source, caller, reader)
	if with, ok := registrationWasChecked(ctx, source, caller); !ok || with != reader {
		t.Fatal("lost the checked source before writing it, or whose connection it was read with", with)
	}
	for _, change := range []func(*registrationSource){
		func(s *registrationSource) { s.packageID += "-other" },
		func(s *registrationSource) { s.accountID += "-other" },
		func(s *registrationSource) { s.credentialID = "" },
		func(s *registrationSource) { s.repo.name += "-other" },
		func(s *registrationSource) { s.ref = "other" },
	} {
		changed := source
		change(&changed)
		if _, ok := registrationWasChecked(ctx, changed, caller); ok {
			t.Fatal("a different source reused a registration check")
		}
	}
	for _, person := range []string{"another", reader, ""} {
		if _, ok := registrationWasChecked(ctx, source, person); ok {
			t.Fatal("a different caller reused a registration check", person)
		}
	}
	if _, ok := registrationWasChecked(context.Background(), source, caller); ok {
		t.Fatal("a different request reused a registration check")
	}
}

// A source leaves a repository of the platform only while the connection that it has may write there.
// Whoever owns the instance moves it on without that.
func TestASourceLeavesAPlatformRepositoryWithItsGrantOrByTheInstanceOwner(t *testing.T) {
	discoverytest.BothWays(t, testASourceLeavesAPlatformRepositoryWithItsGrantOrByTheInstanceOwner)
}

func testASourceLeavesAPlatformRepositoryWithItsGrantOrByTheInstanceOwner(t *testing.T) {
	const person = "v1:identity:user:u1"
	for role, leaves := range map[auth.Role]bool{auth.RoleDeveloper: false, auth.RoleOwner: true} {
		e, _, _ := sourceOf(t)
		old := maps.Clone(e.source)
		old["repoUrl"], old["credentialId"] = "https://github.com/MemQL/OS", credentialConcept+":taken-back"
		final := maps.Clone(old)
		final["repoUrl"], final["credentialId"] = "https://github.com/example/project", ""
		src, err := readRegistrationSource(final, "id")
		if err != nil {
			t.Fatal(err)
		}
		ctx := withCheckedRegistration(auth.ContextWithAccess(t.Context(), &auth.AccessContext{UserId: person, Role: role}), src, person, person)
		err = CheckSourceWrite(ctx, &memql.GuardedWrite{ID: value(old, "id"), Prior: old, Engine: e}, final)
		if _, over := errors.AsType[endedConnection](err); (err == nil) != leaves || over == leaves {
			t.Errorf("a %s moves it away: %v", role, err)
		}
	}
}

func TestSourceWriteCanRepairOldURLButCannotReactivateIt(t *testing.T) {
	ctx := auth.ContextWithUserActor(context.Background(), "owner")
	old := map[string]any{"id": "v1:deployables:package:one", "accountId": "self", "ownerUserId": "owner", "repoUrl": "unsupported", "sourceKind": "repo", "status": "archived"}
	final := maps.Clone(old)
	final["repoUrl"] = "https://github.com/example/project"
	src, err := readRegistrationSource(final, "id")
	if err != nil {
		t.Fatal(err)
	}
	w := &memql.GuardedWrite{ID: old["id"].(string), Prior: old}
	if err := CheckSourceWrite(withCheckedRegistration(ctx, src, "owner", "owner"), w, final); err != nil {
		t.Fatalf("could not replace the old unsupported address with a checked project: %v", err)
	}
	// A valid URL alone cannot reactivate an earlier registration. The
	// canceled request cannot complete a fresh check.
	old["repoUrl"] = final["repoUrl"]
	final["status"] = "active"
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := CheckSourceWrite(ctx, w, final); err == nil {
		t.Fatal("reactivation skipped source qualification")
	}
	final["repoUrl"] = "unsupported"
	if err := CheckSourceWrite(ctx, w, final); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Fatalf("a new invalid address was not refused as invalid: %v", err)
	}
}
