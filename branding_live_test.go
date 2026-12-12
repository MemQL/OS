//go:build live

package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"testing"

	"github.com/MemQL/Engine/component/language/parser"
	"github.com/MemQL/Engine/sdk/go/client"
)

// Exercise Branding with the same signed-in people who use Deployables.
// A kit is selected within the output's account, even for a cluster owner.
func verifyBrandKits(t *testing.T, ctx context.Context, owner, dev, admin *livePerson) {
	t.Helper()
	const (
		self  = "v1:accounts:account:self"
		other = "v1:accounts:account:brand-test"
	)
	one := func(p *livePerson, name string, args map[string]any) client.Row {
		t.Helper()
		rows := p.mustRows(t, ctx, name, call(t, "builtin "+name, args))
		if len(rows) != 1 {
			t.Fatalf("%s returned %d kits", name, len(rows))
		}
		for _, key := range []string{"kitId", "name", "revision"} {
			if value, _ := rows[0][key].(string); value == "" {
				t.Fatalf("%s omitted %s", name, key)
			}
		}
		return rows[0]
	}
	refused := func(p *livePerson, name, text string) string {
		t.Helper()
		_, err := p.queries.ExecuteNamed(ctx, name, text)
		var reply *client.QueryError
		if !errors.As(err, &reply) || !engineReference.MatchString(reply.Reference) || reply.Message != "Something went wrong. Contact an administrator with this reference." {
			t.Fatalf("%s: expected safe refusal with a reference, got %v", name, err)
		}
		return reply.Code
	}
	reject := func(p *livePerson, name string, args map[string]any) string {
		t.Helper()
		return refused(p, name, call(t, "builtin "+name, args))
	}
	defaultFor := func(p *livePerson, account string) client.Row {
		t.Helper()
		row := one(p, "brandKitResolve", map[string]any{"accountId": account})
		if row["isDefault"] != true || row["status"] != "active" || row["light"] == nil || row["dark"] == nil {
			t.Fatal("missing active default with both modes")
		}
		return row
	}
	// The SDK returns short IDs on the wire. Exercise both input spellings.
	starter := defaultFor(owner, "self")
	shared := defaultFor(dev, self)
	if starter["accountId"] != "self" || shared["accountId"] != "self" || starter["kitId"] != shared["kitId"] || starter["revision"] != shared["revision"] {
		t.Fatalf("starter mismatched account=%q vs %q, same ID=%t, same revision=%t", starter["accountId"], shared["accountId"], starter["kitId"] == shared["kitId"], starter["revision"] == shared["revision"])
	}
	if code := reject(admin, "brandKitResolve", map[string]any{"accountId": self}); code != "PermissionDenied" {
		t.Fatalf("admin read returned %s", code)
	}
	light := map[string]any{"background": "#ffffff", "text": "#111111", "accent": "#004488", "onAccent": "#ffffff"}
	dark := map[string]any{"background": "#111111", "text": "#ffffff", "accent": "#bbddff", "onAccent": "#111111"}
	create := map[string]any{"accountId": "self", "name": "Ocean", "light": light, "dark": dark}
	if code := reject(dev, "brandKitCreate", create); code != "PermissionDenied" {
		t.Fatalf("developer create returned %s", code)
	}
	bad := maps.Clone(create)
	bad["dark"] = light
	if code := reject(owner, "brandKitCreate", bad); code != "InvalidArgument" {
		t.Fatalf("invalid dark mode returned %s", code)
	}
	created := one(owner, "brandKitCreate", create)
	if created["accountId"] != "self" || created["isDefault"] != false || created["kitId"] == starter["kitId"] || !reflect.DeepEqual(created["light"], light) || !reflect.DeepEqual(created["dark"], dark) {
		t.Fatal("kit was not saved separately with both supplied modes")
	}
	id := created["kitId"].(string)
	update := maps.Clone(create)
	update["name"], update["kitId"], update["expectedRevision"] = "Deep ocean", id, created["revision"]
	updated := one(owner, "brandKitUpdate", update)
	if updated["revision"] == created["revision"] || updated["name"] != update["name"] || updated["kitId"] != id {
		t.Fatal("updating a kit did not advance its revision")
	}
	if chosen := one(dev, "brandKitResolve", map[string]any{"accountId": self, "kitId": id}); chosen["kitId"] != id || chosen["revision"] != updated["revision"] || chosen["isDefault"] != false {
		t.Fatal("explicit selection did not resolve the updated non-default kit")
	}
	update["name"] = "Obsolete edit"
	reject(owner, "brandKitUpdate", update)

	selectKit := map[string]any{"accountId": self, "kitId": id, "expectedDefaultId": starter["kitId"]}
	reject(dev, "brandKitSelectDefault", selectKit)
	if defaultFor(owner, self)["kitId"] != starter["kitId"] {
		t.Fatal("non-default edits or refused selection changed the default")
	}
	one(owner, "brandKitSelectDefault", selectKit)
	remove := map[string]any{"accountId": self, "kitId": id, "expectedRevision": updated["revision"]}
	reject(owner, "brandKitDelete", remove)
	refused(owner, "insert", fmt.Sprintf(`insert("v1:branding:brandKit", id=%s, payload={"name":"Bypass"})`, parser.QuoteString(id)))

	owner.mustRows(t, ctx, "createClientAccount", call(t, "mutation createClientAccount", map[string]any{"accountId": other, "name": "Secondary"}))
	list := func(account string) []client.Row {
		t.Helper()
		return owner.mustRows(t, ctx, "brandKitList", call(t, "builtin brandKitList", map[string]any{"accountId": account}))
	}
	second := defaultFor(owner, other)
	if rows := list(other); len(rows) != 1 || rows[0]["accountId"] != "brand-test" || rows[0]["kitId"] != second["kitId"] {
		t.Fatal("listing kits leaked a different account's rows")
	}
	if code := reject(dev, "brandKitResolve", map[string]any{"accountId": other}); code != "PermissionDenied" {
		t.Fatalf("nonmember read returned %s", code)
	}
	if second["accountId"] != "brand-test" || second["kitId"] == id || second["kitId"] == starter["kitId"] {
		t.Fatal("new account inherited another account's kit")
	}
	// Both accounts admit this owner. A valid revision from one still cannot
	// authorize an edit, a read, or a default selection in the other.
	foreign := maps.Clone(update)
	foreign["accountId"], foreign["expectedRevision"] = other, updated["revision"]
	reject(owner, "brandKitUpdate", foreign)
	reject(owner, "brandKitResolve", map[string]any{"accountId": other, "kitId": id})
	reject(owner, "brandKitSelectDefault", map[string]any{"accountId": other, "kitId": id, "expectedDefaultId": second["kitId"]})
	if defaultFor(owner, other)["kitId"] != second["kitId"] {
		t.Fatal("another account's kit became the default")
	}
	// Customize the virtual starter. Its first edit persists the same ID.
	custom := maps.Clone(create)
	custom["accountId"], custom["kitId"], custom["expectedRevision"] = other, second["kitId"], second["revision"]
	saved := one(owner, "brandKitUpdate", custom)
	if got := defaultFor(owner, other); got["kitId"] != second["kitId"] || got["revision"] == second["revision"] || got["revision"] != saved["revision"] || got["name"] != custom["name"] || !reflect.DeepEqual(got["light"], light) || !reflect.DeepEqual(got["dark"], dark) {
		t.Fatal("customized starter did not persist in its account")
	}
	dropStarter := map[string]any{"accountId": other, "kitId": second["kitId"], "expectedRevision": saved["revision"]}
	reject(owner, "brandKitDelete", dropStarter)
	replacement := one(owner, "brandKitCreate", map[string]any{"accountId": other, "name": "Replacement", "light": light, "dark": dark})
	one(owner, "brandKitSelectDefault", map[string]any{"accountId": other, "kitId": replacement["kitId"], "expectedDefaultId": second["kitId"]})
	reject(owner, "brandKitSelectDefault", map[string]any{"accountId": other, "kitId": second["kitId"], "expectedDefaultId": second["kitId"]})
	one(owner, "brandKitDelete", dropStarter)
	reject(owner, "brandKitResolve", map[string]any{"accountId": other, "kitId": second["kitId"]})
	if rows := list(other); len(rows) != 1 || rows[0]["kitId"] != replacement["kitId"] || defaultFor(owner, other)["kitId"] != replacement["kitId"] {
		t.Fatal("deleting a customized starter resurrected it or lost its replacement")
	}
	if got := defaultFor(dev, self); got["kitId"] != id || got["name"] != updated["name"] || got["revision"] != updated["revision"] {
		t.Fatal("a refused write changed the selected kit")
	}
	one(owner, "brandKitSelectDefault", map[string]any{"accountId": self, "kitId": starter["kitId"], "expectedDefaultId": id})
	if deleted := one(owner, "brandKitDelete", remove); deleted["status"] != "archived" || deleted["kitId"] != id {
		t.Fatal("delete did not archive the selected row")
	}
	reject(owner, "brandKitResolve", map[string]any{"accountId": self, "kitId": id})
	if defaultFor(dev, self)["kitId"] != starter["kitId"] {
		t.Fatal("deletion changed the account default")
	}
	if rows := list(self); len(rows) != 1 || rows[0]["kitId"] != starter["kitId"] || rows[0]["isDefault"] != true {
		t.Fatal("listing kits after deletion must return the active starter alone")
	}
	// Push the default and archived starter beyond the first storage page.
	// The listing must still have every active kit exactly once.
	want := map[any]bool{replacement["kitId"]: true}
	for i := 0; i < 51; i++ {
		k := one(owner, "brandKitCreate", map[string]any{"accountId": other, "name": fmt.Sprintf("Edition %d", i), "light": light, "dark": dark})
		want[k["kitId"]] = false
	}
	for _, row := range list(other) {
		isDefault, ok := want[row["kitId"]]
		if !ok || row["accountId"] != "brand-test" || row["isDefault"] != isDefault {
			t.Fatal("duplicate, unexpected account or wrong default across pages")
		}
		delete(want, row["kitId"])
	}
	if len(want) != 0 {
		t.Fatalf("listing skipped %d kits across pages", len(want))
	}
	verifyBrandKitRace(t, ctx, owner)
}

// A second stream lets the two requests race even if each stream serves
// its own calls in order.
func verifyBrandKitRace(t *testing.T, ctx context.Context, owner *livePerson) {
	t.Helper()
	peer := &livePerson{token: owner.token}
	peer.connect(t, ctx, os.Getenv("LIVE_API_STREAM"))
	run := func(name string, args map[string]any) client.Row {
		t.Helper()
		rows := owner.mustRows(t, ctx, name, call(t, "builtin "+name, args))
		if len(rows) != 1 {
			t.Fatalf("%s returned %d rows", name, len(rows))
		}
		return rows[0]
	}
	self := map[string]any{"accountId": "self"}
	starter := run("brandKitResolve", self)
	kit := run("brandKitCreate", map[string]any{"accountId": "self", "name": "Candidate", "light": starter["light"], "dark": starter["dark"]})
	selectKit := map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedDefaultId": starter["kitId"]}
	remove := map[string]any{"accountId": "self", "kitId": kit["kitId"], "expectedRevision": kit["revision"]}
	start := make(chan struct{})
	compete := func(p *livePerson, name string, args map[string]any) <-chan error {
		t.Helper()
		query := call(t, "builtin "+name, args)
		done := make(chan error, 1)
		go func() {
			<-start
			_, err := p.queries.ExecuteNamed(ctx, name, query)
			done <- err
		}()
		return done
	}
	selected := compete(owner, "brandKitSelectDefault", selectKit)
	deleted := compete(peer, "brandKitDelete", remove)
	close(start)
	selErr, delErr := <-selected, <-deleted
	if (selErr == nil) == (delErr == nil) {
		t.Fatalf("expected one winner, select=%v delete=%v", selErr, delErr)
	}
	want, loser := starter["kitId"], selErr
	if selErr == nil {
		want, loser = kit["kitId"], delErr
	}
	var refusal *client.QueryError
	if !errors.As(loser, &refusal) || !engineReference.MatchString(refusal.Reference) || (refusal.Code != "InvalidArgument" && refusal.Code != "PermissionDenied") {
		t.Fatalf("expected a typed refusal with a reference, got %v", loser)
	}
	if row := run("brandKitResolve", self); row["kitId"] != want || row["isDefault"] != true || row["status"] != "active" {
		t.Fatal("concurrent selection and deletion left the wrong active default")
	}
	if selErr == nil {
		run("brandKitSelectDefault", map[string]any{"accountId": "self", "kitId": starter["kitId"], "expectedDefaultId": kit["kitId"]})
		run("brandKitDelete", remove)
	}
	if rows := owner.mustRows(t, ctx, "brandKitList", call(t, "builtin brandKitList", self)); len(rows) != 1 || rows[0]["kitId"] != starter["kitId"] || rows[0]["isDefault"] != true {
		t.Fatal("the race candidate survived deletion or the starter was not restored")
	}
}
