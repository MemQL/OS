//go:build live && e7

package main

import (
	"context"
	"os"
	"testing"
	"time"
)

// Claim and authenticate on bare Engine before installing OS. Store the bearer
// only in the disposable install's private directory, across the node rollout.
func TestReleaseEngineOwner(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	owner := claimOwner(t, ctx, requiredTestEnv(t, "E7_IDENTITY_ADDRESS"))
	owner.connect(t, ctx, requiredTestEnv(t, "E7_API_ADDRESS"))
	rows := owner.mustRows(t, ctx, "currentUser", call(t, "query currentUser", nil))
	if len(rows) != 1 || rows[0]["role"] != "owner" {
		t.Fatal("bare Engine did not answer as the first owner")
	}
	if err := os.WriteFile(requiredTestEnv(t, "D8_OWNER_FILE"), []byte(owner.token), 0600); err != nil {
		t.Fatal(err)
	}
}

// Keep the same instance, keys and first owner when installing the OS workloads.
func TestDeployOnReleaseImages(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	token, err := os.ReadFile(requiredTestEnv(t, "D8_OWNER_FILE"))
	if err != nil || len(token) == 0 {
		t.Fatal("expected the owner of the bare instance")
	}
	operator := testOperator{
		endpoint: requiredTestEnv(t, "E7_API_ADDRESS"), bearer: string(token),
		sourceToken: requiredTestEnv(t, "E7_SOURCE_TOKEN"),
	}
	operator.publishSample(t, ctx, "d8-sample", requiredTestEnv(t, "E7_SITE_DOMAIN"),
		requiredTestEnv(t, "E7_SITES_ADDRESS"), "published on the local cluster")
}
