package pipelines

import (
	"context"
	"errors"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"maps"
	"testing"
)

func TestCheckedRegistrationOnlyAppliesToTheSameWrite(t *testing.T) {
	source := registrationSource{packageID: "v1:deployables:package:one", accountID: "v1:accounts:account:self", credentialID: "v1:pipelines:sourceCredential:one", repo: githubRepo{"example", "project"}, ref: "main"}
	caller := "v1:identity:user:owner"
	ctx := withCheckedRegistration(context.Background(), source, caller)
	if !registrationWasChecked(ctx, source, caller) {
		t.Fatal("lost the checked source before writing it")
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
		if registrationWasChecked(ctx, changed, caller) {
			t.Fatal("a different source reused a registration check")
		}
	}
	if registrationWasChecked(ctx, source, "another") || registrationWasChecked(context.Background(), source, caller) {
		t.Fatal("a different caller or request reused a registration check")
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
	if err := CheckSourceWrite(withCheckedRegistration(ctx, src, "owner"), w, final); err != nil {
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
