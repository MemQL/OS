//go:build live

package live

import (
	"context"
	"github.com/MemQL/Engine/component/database/dbtest"
	"strings"
	"testing"
	"time"
)

func TestInterfaceChangesLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	t.Setenv("MEMQL_DATABASE_DSN", dbtest.EmptyDatabase(t, "interface changes"))
	t.Setenv("MEMQL_FILE_STORAGE_DIR", t.TempDir())
	t.Setenv("MEMQL_DOMAIN", "example.test")
	_, identity, _ := startSourceTestNode(t, ctx, "identity")
	t.Setenv("MEMQL_IDENTITY_VERIFIER_BASE_URL", "http://"+identity)
	_, _, api := startSourceTestNode(t, ctx, "bff")
	owner := claimOwner(t, ctx, identity)
	owner.connect(t, ctx, api)
	watcher := &livePerson{token: owner.token}
	watcher.connect(t, ctx, api)
	scope := navigationScope(t, discoveryRead(t, ctx, owner, "myApps", nil))
	const op = "interfaceChanges"
	watch := func(name string) fm { return fm{"scope": scope, "operation": name} }
	for _, name := range []string{"senderIdentitiesForAccount", "templatesForAccount", "journeys", "audiences"} {
		navigationScope(t, discoveryRead(t, ctx, watcher, op, watch(name)))
	}
	for _, args := range []fm{watch("campaignSaveAudience"), watch("audienceById"), watch("deployableSection"), {"scope": strings.Repeat("0", 64), "operation": "audiences"}} {
		discoveryDenied(t, ctx, watcher, op, args)
	}
	args := watch("audiences")
	initial := watcher.mustRows(t, ctx, op, call(t, "builtin "+op, args))[0]
	revision, ok := initial["revision"].(string)
	if !ok || len(revision) != 64 || initial["scope"] != scope {
		t.Fatal("no initial revision")
	}
	args["after"] = revision
	request := call(t, "builtin "+op, args)
	result := make(chan bool, 1)
	go func() {
		reply, err := watcher.queries.ExecuteNamed(ctx, op, request)
		if err != nil || len(reply.Rows()) != 1 {
			result <- false
			return
		}
		row := reply.Rows()[0]
		delete(row, "createdAt")
		delete(row, "id")
		delete(row, "concept")
		next, _ := row["revision"].(string)
		result <- len(row) == 2 && len(next) == 64 && next != revision && row["scope"] == scope
	}()
	select {
	case <-result:
		t.Fatal("spurious change")
	case <-time.After(300 * time.Millisecond):
	}
	owner.mustRows(t, ctx, "campaignSaveAudience", call(t, "builtin campaignSaveAudience", fm{"accountId": "self", "audienceId": "change", "name": "Visible", "confirmation": "required", "status": "active", "expectedVersion": "new"}))
	select {
	case changed := <-result:
		if !changed {
			t.Fatal("expected only a new scoped revision")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event before heartbeat")
	}
	replay := watcher.mustRows(t, ctx, op, request)[0]
	if replay["revision"] == revision {
		t.Fatal("missed change while away")
	}

	args["after"] = replay["revision"]
	start := time.Now()
	beat := watcher.mustRows(t, ctx, op, call(t, "builtin "+op, args))[0]
	if beat["revision"] != args["after"] || time.Since(start) < 9*time.Second {
		t.Fatal("unchanged list did not hold for heartbeat")
	}
}
