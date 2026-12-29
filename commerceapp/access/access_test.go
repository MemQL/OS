package access

import (
	"context"
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func as(role auth.Role, person string, synthetic bool) context.Context {
	return auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: person, Role: role, Synthetic: synthetic})
}

func TestBusinessGrant(t *testing.T) { discoverytest.BothWays(t, testBusinessGrant) }

func testBusinessGrant(t *testing.T) {
	alex := as(auth.RoleWriter, "alex", false)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("self/alex")))
	for _, raw := range []string{"", "*", digest + "-x", digest + ",*", digest + ","} {
		t.Setenv("MEMQL_COMMERCE_READERS_SHA256", raw)
		if Allows(alex, "self", "alex") {
			t.Fatal("malformed or missing grant")
		}
	}
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", digest)
	if !Allows(alex, "self", "alex") || !Allows(alex, "v1:accounts:account:self", "v1:identity:user:alex") || Allows(alex, "different", "alex") || Allows(alex, "self", "another") || Allows(alex, "self", "another:alex") || Allows(alex, "self", "v1:identity:group:alex") {
		t.Fatal("incorrect business restriction")
	}
}

// Whoever owns the instance reads the sales with no list, in their own call. No other role on
// the instance does, nor the server at its own work.
func TestWhoeverOwnsTheInstance(t *testing.T) { discoverytest.BothWays(t, testWhoeverOwnsTheInstance) }

func testWhoeverOwnsTheInstance(t *testing.T) {
	for _, list := range []string{"", "*"} {
		t.Setenv("MEMQL_COMMERCE_READERS_SHA256", list)
		for _, id := range []string{"alex", "v1:identity:user:alex"} {
			if !Allows(as(auth.RoleOwner, id, false), "self", "alex") || !Allows(as(auth.RoleOwner, "alex", false), "self", id) {
				t.Error("whoever owns the instance is refused")
			}
			if Allows(as(auth.RoleOwner, id, false), "client", "alex") {
				t.Error("whoever owns the instance reads the sales of another account with no list")
			}
		}
		for what, ctx := range map[string]context.Context{
			"a developer": as(auth.RoleDeveloper, "alex", false), "an admin": as(auth.RoleAdmin, "alex", false),
			"the owner, for somebody else": as(auth.RoleOwner, "boss", false), "the server": as(auth.RoleOwner, "alex", true), "nobody": context.Background(),
		} {
			if Allows(ctx, "self", "alex") {
				t.Errorf("%s reads the sales", what)
			}
		}
	}
}
