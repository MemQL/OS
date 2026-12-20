//go:build live

package live

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
)

// Exercise the real HTTP gateway, signed-in renderer, generated actions module,
// scoped queries and grant checks. Each viewport has its own empty database.
func TestInterfaceAcceptanceLive(t *testing.T) {
	if os.Getenv("BROWSER") == "" {
		t.Skip("requires BROWSER")
	}
	for _, mode := range []string{"phone", "desktop"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
			defer cancel()
			t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "interface acceptance"))
			t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
			t.Setenv("MEMQL_DOMAIN", "example.test")
			_, identity, _ := startSourceTestNode(t, ctx, "identity")
			t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
			_, apiHTTP, api := startSourceTestNode(t, ctx, "bff")
			owner := claimOwner(t, ctx, identity)
			owner.connect(t, ctx, api)
			person := enrol(t, ctx, identity, owner, "developer")
			owner.mustRows(t, ctx, "groupMemberAdd", call(t, "builtin groupMemberAdd", fm{"groupId": "acct-self", "userId": "developer-one"}))
			person.signIn(t, ctx, identity, "member")
			person.connect(t, ctx, api)
			grant := owner.mustRows(t, ctx, "grantSet", call(t, "builtin grantSet", fm{"subjectKind": "user", "subjectId": "developer-one", "verb": "execute", "resourceType": "app:campaigns/manage", "effect": "allow"}))[0]
			if grant["ok"] != true {
				t.Fatal("cannot grant")
			}
			// Three exact server pages. The terminal full page can carry a cursor
			// yet have no following rows. A fourth partial page arrives during the test.
			for i := 1; i <= 150; i++ {
				owner.mustRows(t, ctx, "campaignSaveAudience", call(t, "builtin campaignSaveAudience", fm{"accountId": "self", "audienceId": fmt.Sprintf("row%03d", i), "name": fmt.Sprintf("Audience %03d", i), "confirmation": "required", "status": "active", "expectedVersion": "new"}))
			}
			scope := navigationScope(t, discoveryRead(t, ctx, person, "myApps", nil))
			discoveryDenied(t, ctx, person, "interfaceChanges", fm{"scope": scope, "operation": "audiences", "page": "bad!"})
			_, sites, _ := startSourceTestNode(t, ctx, "sites")
			revoked, removed := false, false
			runInterfaceBrowser(t, ctx, sites, apiHTTP, person.token, mode, "test/acceptance.live.ts", func() {
				if removed {
					t.Fatal("repeated revocation")
				}
				if revoked {
					owner.mustRows(t, ctx, "groupMemberRemove", call(t, "builtin groupMemberRemove", fm{"groupId": "acct-self", "userId": "developer-one"}))
					removed = true
					return
				}
				revoked = true
				result := owner.mustRows(t, ctx, "grantRevoke", call(t, "builtin grantRevoke", fm{"grantId": grant["grantId"]}))[0]
				if result["ok"] != true {
					t.Fatal("revoke failed")
				}
			})
			if !revoked || !removed {
				t.Fatal("never revoked")
			}
			discoveryDenied(t, ctx, person, "appForMe", fm{"app": "campaigns"})
			if _, err := person.queries.ExecuteNamed(ctx, "campaignSaveAudience", call(t, "builtin campaignSaveAudience", fm{"accountId": "self", "audienceId": "blocked", "name": "Blocked", "confirmation": "required", "status": "active", "expectedVersion": "new"})); err == nil {
				t.Fatal("write succeeded after revoke")
			}
			if got := owner.mustRows(t, ctx, "audienceById", call(t, "query audienceById", fm{"audienceId": "row001"}))[0]; got["name"] != "Audience 001" {
				t.Fatal("unexpected edit after revoke")
			}
		})
	}
}
