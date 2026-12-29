package wholesale

// ticks_test.go -- Wholesale where places decide: whoever is ticked for a permission does what
// it says, whether or not they are shown websites, and nobody without it does.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/wholesale/program"
)

// ticked answers a question about a right as the Engine does of a member with these ticks.
func ticked(permissions ...string) func(context.Context, string, string, string) bool {
	standing := auth.Standing{Place: auth.PlaceMember, Ticks: permissions}
	return func(_ context.Context, account, verb, resource string) bool {
		return bareID(account) == bareID(theAccount) && standing.Holds(verb, resource)
	}
}

func unreadRight(ctx context.Context, _, _, _ string) bool {
	auth.NoteReadFailure(ctx, errors.New("the database is unreachable"))
	return false
}

func aMember() context.Context {
	return auth.ContextWithClaims(auth.ContextWithAccess(context.Background(), &auth.AccessContext{UserId: "v1:identity:user:member-1", Role: auth.RoleMember}), map[string]any{"sub": "v1:identity:user:member-1"})
}

func TestSettingAStoreUpGoesByItsPermission(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	calls := map[string]func(*Provider) error{
		"its settings": func(p *Provider) error {
			_, err := p.setSettings(aMember(), setUp(theStore, theSite, false), 0)
			return err
		},
		"its team": func(p *Provider) error { _, err := p.setTeam(aMember(), named(theTeam, theSender), 0); return err },
	}
	world := func(may func(context.Context, string, string, string) bool) (*Provider, *fakeEngine) {
		f := storeTelling(t, nil)
		f.answer(t, "siteById", siteArgs(theSite), aSite())
		p := providerOn(f)
		p.capable = may
		return p, f
	}
	for what, call := range calls {
		p, f := world(ticked("wholesale/see", "wholesale/set-up"))
		if err := call(p); err != nil {
			t.Errorf("%s with the permission: %v", what, err)
			continue
		}
		wrote := f.writes(t)
		if len(wrote) != 1 || auth.ActorFromContext(wrote[0].ctx) != "v1:identity:user:member-1" {
			t.Errorf("%s: %d writes, not on record for whoever asked", what, len(wrote))
		}
		for _, read := range f.reads("siteById") {
			if ac, _ := auth.AccessFromContext(read.ctx); ac == nil || !ac.Synthetic {
				t.Errorf("%s: the website was not read as the instance", what)
			}
		}
		p, f = world(ticked("wholesale/see", "wholesale/decide", "wholesale/reveal", "deployables/see"))
		if err := call(p); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s with all the others: %v", what, err)
		} else if what == "its team" && !strings.Contains(err.Error(), `"Set up wholesale"`) {
			t.Errorf("%s with all the others doesn't name the permission: %v", what, err)
		}
		f.noWrite(t, what+" with all the others")
		p, f = world(unreadRight)
		if err := call(p); !discoverytest.TriesAgain(err) {
			t.Errorf("%s when the right could not be read: %v", what, err)
		}
		f.noWrite(t, what+" when the right could not be read")
	}
}

// Naming a team lasts longer than its answer. One that was let through finishes and writes the
// team alone. The next is refused.
func TestNamingATeamFinishesAndNoneBeginsOnceThePermissionIsGone(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	f, may, gone := storeTelling(t, nil), ticked("wholesale/see", "wholesale/set-up"), false
	p := providerOn(f)
	p.capable = func(ctx context.Context, account, verb, resource string) bool {
		held := !gone && may(ctx, account, verb, resource)
		gone = true
		return held
	}
	if _, err := p.setTeam(aMember(), named(theTeam, theSender), 0); err != nil {
		t.Errorf("a change that was let through: %v", err)
	}
	wrote := f.writes(t)
	if len(wrote) != 1 || wrote[0].mutation != "setWholesaleTeamRow" {
		t.Errorf("it wrote %v", wrote)
	}
	if _, err := p.setTeam(aMember(), named("other@example.test", theSender), 0); !errors.Is(err, memql.ErrCapabilityNotHeld) || len(f.writes(t)) != len(wrote) {
		t.Errorf("the next change: %v, after %d writes", err, len(f.writes(t)))
	}
}

// Which fields a store asks for takes the permission for sealed ones too, and says so.
func TestTheFieldsOfAStoreTakeAnotherPermission(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	for _, c := range []struct {
		ticks []string
		may   bool
	}{{[]string{"wholesale/see", "wholesale/set-up"}, false}, {[]string{"wholesale/see", "wholesale/set-up", "wholesale/reveal"}, true}} {
		f := storeTelling(t, nil)
		f.answer(t, "siteById", siteArgs(theSite), aSite())
		p := providerOn(f)
		p.capable = ticked(c.ticks...)
		args := setUp(theStore, theSite, false)
		args["fields"] = []any{map[string]any{"name": "taxId", "maxLength": int64(20), "sealed": true}}
		_, err := p.setSettings(aMember(), args, 0)
		if c.may && err != nil || !c.may && (!errors.Is(err, memql.ErrCapabilityNotHeld) || !strings.Contains(err.Error(), `"Open a sealed tax number"`)) {
			t.Errorf("with %v: %v", c.ticks, err)
		}
		if !c.may {
			f.noWrite(t, "without the permission for sealed fields")
		}
	}
}

// A website that somebody may not set up is told as one that is not there.
func TestAWebsiteThatIsNotTheirsIsToldAsNone(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	f := newEngine()
	f.answer(t, "siteById", siteArgs("site-b"), siteRow("site-b", theOwner, anotherAccount, theStore))
	f.answer(t, "siteById", siteArgs("site-c"), siteRow("site-c", theOwner, anotherAccount, "store-other"))
	p := providerOn(f)
	p.capable = ticked("wholesale/see", "wholesale/set-up")
	says := func(site string) string {
		_, err := p.setSettings(aMember(), setUp(theStore, site, true), 0)
		if !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s: %v", site, err)
			return ""
		}
		return strings.ReplaceAll(err.Error(), site, "…")
	}
	if none := says("site-none"); says("site-b") != none || says("site-c") != none {
		t.Errorf("one that is not there: %q, theirs: %q, %q", none, says("site-b"), says("site-c"))
	}
	f.noWrite(t, "a website of another account")
}

func TestDecidingOnApplicationsGoesByItsPermission(t *testing.T) {
	t.Setenv("MEMQL_GENERATED_CHANGES", "on")
	t.Cleanup(auth.SetPlacesDecide(true))
	const account = "v1:accounts:account:self"
	owner := "v1:identity:user:" + discoverytest.Person
	row := func(kind, id string, fields map[string]any) discoverytest.Row {
		all := map[string]any{"accountId": account, "ownerUserId": owner, "siteId": "shop", "storeId": "store"}
		for k, v := range fields {
			all[k] = v
		}
		return discoverytest.Row{Kind: kind, ID: id, Fields: all}
	}
	e := discoverytest.Instance(t, auth.RoleOwner, false, "", slices.Concat(
		discoverytest.OnTheTeam("decides", auth.PlaceMember, "wholesale/see", "wholesale/decide"),
		discoverytest.OnTheTeam("others", auth.PlaceMember, "wholesale/see", "wholesale/reveal", "wholesale/set-up", "deployables/see", "deployables/publish"),
		discoverytest.OnTheTeam("manages", auth.PlaceManager),
		[]discoverytest.Row{
			{Kind: "v1:deployables:site", ID: "shop", Fields: map[string]any{"accountId": account, "ownerUserId": owner, "hostname": "shop.example.test", "kind": "shopify_storefront", "status": "live", "binding": map[string]any{"storeId": "store"}}},
			row(settingsConcept, "store", nil), row(applicationConcept, "one", map[string]any{"companyName": "Company"}),
		})...)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) // as every row there is
	review, err := program.Read(program.Scope{Account: account, Site: "shop", Store: "store", Owner: owner}, "", "", "", func(string) ([]map[string]any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{engine: e, capable: e.OrganizationCapable}
	for _, c := range []struct {
		who     string
		role    auth.Role
		decides bool
	}{{discoverytest.Person, auth.RoleOwner, true}, {"manages", auth.RoleManager, true}, {"decides", auth.RoleMember, true}, {"others", auth.RoleMember, false}} {
		call := discoverytest.CallOf(c.who, c.role, "self", nil)
		change := map[string]any{"accountId": account, "siteId": "shop", "storeId": "store", "programRevision": review.Revision(userRef(c.who), at, at, time.Time{})}
		for what, ask := range map[string]func(context.Context) error{
			"the program": func(ctx context.Context) error { _, err := p.currentMerchant(ctx, change, false); return err },
			"an application": func(ctx context.Context) error {
				_, err := p.currentMerchant(ctx, map[string]any{"applicationId": "one"}, true)
				return err
			},
		} {
			if err := ask(call); c.decides && err != nil || !c.decides && !errors.Is(err, denied) {
				t.Errorf("%s decides on %s: %v", c.who, what, err)
			}
			if c.who == "decides" {
				discoverytest.NeverRefused(t, what, call, func(ctx context.Context) error { return discoverytest.Told(ctx, ask) })
			}
		}
	}
}

// What the catalogue offers about a store takes no permission of another app.
func TestTheCatalogueOffersAStoreByWholesalesPermissions(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	const account = "v1:accounts:account:self"
	fields := map[string]any{"accountId": account, "ownerUserId": "v1:identity:user:" + discoverytest.Person, "siteId": "shop", "storeId": "store", "applicationsOpen": true}
	e := discoverytest.Instance(t, auth.RoleOwner, false, "", slices.Concat(
		discoverytest.OnTheTeam("sees", auth.PlaceMember, "wholesale/see"),
		discoverytest.OnTheTeam("setsup", auth.PlaceMember, "wholesale/see", "wholesale/set-up"),
		[]discoverytest.Row{
			{Kind: "v1:deployables:site", ID: "shop", Fields: map[string]any{"accountId": account, "ownerUserId": fields["ownerUserId"], "hostname": "shop.example.test", "kind": "shopify_storefront", "status": "live", "binding": map[string]any{"storeId": "store"}}},
			{Kind: settingsConcept, ID: "store", Fields: fields},
		})...)
	if err := e.RegisterIntegration(&Provider{engine: e, capable: e.OrganizationCapable}); err != nil {
		t.Fatal(err)
	}
	for who, setsUp := range map[string]bool{"sees": false, "setsup": true} {
		ctx := discoverytest.CallOf(who, auth.RoleMember, "self", nil)
		answer, err := discovery.Read(ctx, e, "appForMe", map[string]any{"app": "wholesale", "recordId": "store"})
		if err != nil || len(answer.App.Tasks) != 2 {
			t.Errorf("%s is offered %+v, %v", who, answer.App, err)
		}
		r := discovery.Request{Engine: e, Target: discovery.Target{Kind: "store", ID: "store"}}
		r.Session.Account.AccountID = "self"
		r.Facts = inspectStore(ctx, r)
		if mayEditIntake(ctx, r) != setsUp {
			t.Errorf("%s is offered the set-up: %v", who, !setsUp)
		}
	}
}
