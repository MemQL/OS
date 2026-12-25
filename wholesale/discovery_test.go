package wholesale

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	_ "github.com/MemQL/OS/deployables" // whose websites the stores are of
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/wholesale/decisions"
	"github.com/MemQL/OS/wholesale/program"
)

type unreadable struct{ err error }

func (u unreadable) Execute(context.Context, string) (*memql.ExecuteResult, error) {
	return nil, u.err
}

// The reads behind the store's inspection record a read that failed, and
// nothing for a refusal.
func TestAWholesaleReadThatFailedIsRecorded(t *testing.T) {
	broken := errors.New("the database is unreachable")
	for _, read := range []struct{ err, want error }{{broken, broken}, {memql.ErrCapabilityNotHeld, nil}} {
		engine, err := memql.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		p := &Provider{engine: unreadable{read.err}}
		if err := engine.RegisterIntegration(p); err != nil {
			t.Fatal(err)
		}
		for name, ask := range map[string]func(context.Context){
			"store record": func(ctx context.Context) {
				inspectStore(ctx, discovery.Request{Engine: engine, Target: discovery.Target{ID: "s1", Kind: "store"}})
			},
			"the site serving the store": func(ctx context.Context) { p.siteServingStore(ctx, "w1", "s1") },
		} {
			ctx, failures := auth.ContextWithReadFailures(context.Background())
			ctx = discovery.Asking(ctx)
			ask(ctx)
			if got := failures.Err(); !errors.Is(got, read.want) || (got == nil) != (read.want == nil) {
				t.Errorf("%s: a read answering %v left %v", name, read.err, got)
			}
		}
	}
}

// When something that a merchant's change goes by could not be read, nothing is changed,
// and they are told that, and not that the store is not theirs.
func TestNoMerchantIsRefusedForWhatWasNotRead(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	const account, owner = "v1:accounts:account:" + discoverytest.Client, "v1:identity:user:" + discoverytest.Person
	e := discoverytest.Instance(t, auth.RoleWriter, false, "",
		discoverytest.Row{Kind: "v1:accounts:account", ID: discoverytest.Client, Fields: map[string]any{
			"name": "client", "status": "active", "ownerUserId": owner, "allowedApps": []string{"app:interface", "app:deployables", "app:wholesale"}}},
		discoverytest.Row{Kind: "v1:deployables:site", ID: "shop", Fields: map[string]any{
			"accountId": account, "ownerUserId": owner, "hostname": "shop.example.test", "kind": "shopify_storefront", "status": "live", "binding": map[string]any{"storeId": "store"}}},
		discoverytest.Row{Kind: settingsConcept, ID: "store", Fields: map[string]any{
			"accountId": account, "ownerUserId": owner, "siteId": "shop", "storeId": "store"}},
		discoverytest.Row{Kind: applicationConcept, ID: "one", Fields: map[string]any{
			"accountId": account, "ownerUserId": owner, "siteId": "shop", "storeId": "store", "companyName": "Company"}},
		discoverytest.Row{Kind: "v1:rbac:grant", ID: "decides", Fields: map[string]any{
			"subjectKind": "user", "subjectId": discoverytest.Person, "verb": "execute", "resourceType": decisions.Part, "effect": "allow", "active": true}})
	p := &Provider{engine: e, capable: e.OrganizationCapable}
	call := discoverytest.CallIn(auth.RoleWriter, discoverytest.Client, nil)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) // as every row there is
	review, err := program.Read(program.Scope{Account: account, Site: "shop", Store: "store", Owner: owner}, "", "", "", func(string) ([]map[string]any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"accountId": account, "siteId": "shop", "storeId": "store", "programRevision": review.Revision(userRef(discoverytest.Person), at, at, time.Time{})}
	discoverytest.NeverRefused(t, "a change of the program", call, func(ctx context.Context) error {
		return discoverytest.Told(ctx, func(ctx context.Context) error {
			_, err := p.currentMerchant(ctx, args, false)
			return err
		})
	})
	// The page of their website is where they do it, so the same holds of what it calls.
	discoverytest.Plugin(t, e, "packages")
	if err := e.RegisterIntegration(p); err != nil {
		t.Fatal(err)
	}
	for operation, args := range map[string]map[string]any{
		"reject":         {"section": "applications", "selection": "one"},
		"enableFollowUp": {"section": "wholesale"},
	} {
		args["accountId"], args["siteId"] = discoverytest.Client, "shop"
		page, err := discoverytest.Builtin(call, e, "deployableSection", args)
		if err != nil {
			t.Fatal(err)
		}
		args["operation"], args["revision"] = operation, page["revision"]
		discoverytest.NeverRefused(t, operation+" on the page", call, func(ctx context.Context) error {
			_, err := discoverytest.Builtin(ctx, e, "deployableChange", args)
			return err
		})
	}
}
