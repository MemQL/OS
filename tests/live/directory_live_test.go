//go:build live

package live

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
)

// Use a real signed-in session. A selected kit is archived by another
// request between review and confirmation. No stale confirmation may win.
func TestDirectoryLive(t *testing.T) {
	if os.Getenv("BROWSER") == "" {
		t.Skip("requires BROWSER")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "app directory"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", "")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, httpAPI, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	one := func(op string, args fm) fm {
		result := owner.mustRows(t, ctx, op, call(t, "builtin "+op, args))
		if len(result) != 1 {
			t.Fatalf("expected one %s result", op)
		}
		return result[0]
	}
	light := fm{"background": "#ffffff", "text": "#111111", "accent": "#004488", "onAccent": "#ffffff"}
	dark := fm{"background": "#111111", "text": "#ffffff", "accent": "#bbddff", "onAccent": "#111111"}
	owner.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", fm{"accountId": "second", "name": "Secondary"}))
	// Without its own default the second account can legitimately wear
	// the primary account's public look. Make the two views distinct.
	starter := one("brandKitResolve", fm{"accountId": "second"})
	second := one("brandKitCreate", fm{"accountId": "second", "name": "Second look", "light": light, "dark": dark})
	one("brandKitSelectDefault", fm{"accountId": "second", "kitId": second["kitId"], "expectedDefaultId": starter["kitId"]})
	_, sites, _ := startSourceTestNode(t, ctx, "sites")
	for _, mode := range []string{"phone", "desktop"} {
		density, modeName := "compact", "dark"
		if mode == "desktop" {
			density, modeName = "roomy", "light"
		}
		one("interfaceLookSet", fm{"accountId": "self", "mode": modeName, "density": density})
		prior := one("brandKitResolve", fm{"accountId": "self"})
		create := func(name string) fm {
			return one("brandKitCreate", fm{"accountId": "self", "name": name, "light": light, "dark": dark})
		}
		sample := create("Review sample")
		stale := create("Pending change")
		changed := false
		exerciseBrowser(t, ctx, sites, httpAPI, owner.token, mode, "test/directory.live.ts", func() {
			if changed {
				t.Fatal("duplicate archive")
			}
			changed = true
			one("brandKitDelete", fm{"accountId": "self", "kitId": stale["kitId"], "expectedRevision": stale["revision"]})
		}, false)
		owner.connect(t, ctx, api)
		if one("myAccounts", nil)["sessionAccountId"] != "second" {
			t.Fatal("account switch was not saved")
		}
		one("accountSwitch", fm{"accountId": "self"})
		owner.connect(t, ctx, api)
		if !changed || one("brandKitResolve", fm{"accountId": "self"})["kitId"] != sample["kitId"] {
			t.Fatal("wrong default after confirmation")
		}
		one("brandKitSelectDefault", fm{"accountId": "self", "kitId": prior["kitId"], "expectedDefaultId": sample["kitId"]})
		one("brandKitDelete", fm{"accountId": "self", "kitId": sample["kitId"], "expectedRevision": sample["revision"]})
	}
}
