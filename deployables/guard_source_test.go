package deployables

import (
	"context"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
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
