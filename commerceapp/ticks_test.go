package commerce

// ticks_test.go -- the sales where places decide: whoever has the permission commerce/sales
// sees them, and nobody else does.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/internal/licensetest"
)

func TestTheSalesGoByTheirPermission(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	const account = "v1:accounts:account:self"
	listed := sha256.Sum256([]byte("self/listed"))
	t.Setenv("MEMQL_COMMERCE_READERS_SHA256", hex.EncodeToString(listed[:]))
	t.Setenv("MEMQL_COMMERCE_DEVELOPMENT_STORE", "")
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "", slices.Concat(
		discoverytest.OnTheTeam("sells", auth.PlaceMember, "commerce/sales"),
		discoverytest.OnTheTeam("listed", auth.PlaceMember, "deployables/see", "deployables/publish", "deployables/store"),
		discoverytest.OnTheTeam("manages", auth.PlaceManager),
		discoverytest.OnTheTeam("trusted", auth.PlaceManager, "commerce/sales"), // by the Owner
		discoverytest.OnTheTeam("both", auth.PlaceMember, "commerce/sales", "deployables/see"),
		[]discoverytest.Row{
			{Kind: "v1:deployables:site", ID: "shop", Fields: map[string]any{"accountId": account, "hostname": "shop.example.test", "kind": "shopify_storefront", "status": "live", "binding": map[string]any{"storeId": "v1:deployables:store:store"}}},
			{Kind: "v1:deployables:site", ID: "foreign", Fields: map[string]any{"accountId": "v1:accounts:account:" + discoverytest.Client, "hostname": "foreign.example.test", "kind": "shopify_storefront", "status": "live", "binding": map[string]any{"storeId": "v1:deployables:store:store"}}},
			{Kind: "v1:deployables:store", ID: "store", Fields: map[string]any{"accountId": account, "domain": "example.myshopify.com"}},
		})...)
	discoverytest.Plugin(t, engine, "packages")
	p := &provider{engine}
	if err := engine.RegisterIntegration(p); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		who  string
		role auth.Role
		sees bool
	}{{discoverytest.Person, auth.RoleOwner, true}, {"sells", auth.RoleMember, true}, {"listed", auth.RoleMember, false}, {"manages", auth.RoleManager, false},
		{"trusted", auth.RoleManager, true}, {"both", auth.RoleMember, true}} {
		call := discoverytest.CallOf(c.who, c.role, "self", nil)
		store, _, err := p.authorizedReport(call, "self", "shop", "production")
		if c.sees && (err != nil || store.Domain != "example.myshopify.com") || !c.sees && !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s asks for the sales: %v, %v", c.who, store, err)
		}
		if p.CanReport(call, "self", "shop", "production") != c.sees {
			t.Errorf("%s is told otherwise than what they get", c.who)
		}
		answer, err := discovery.Read(call, engine, "myApps", nil)
		if err != nil || slices.ContainsFunc(answer.Apps, func(a discovery.Summary) bool { return a.ID == "commerce" }) != c.sees {
			t.Errorf("%s is offered %+v, %v", c.who, answer.Apps, err)
		}
		app, err := discovery.Read(call, engine, "appForMe", map[string]any{"app": "commerce", "recordId": "shop", "placement": "production"})
		if offered := err == nil && len(app.App.Tasks) > 0; offered != c.sees {
			t.Errorf("%s is offered the report: %v, %v", c.who, offered, err)
		}
		if c.who != "sells" { // who doesn't see websites
			page, err := discoverytest.Builtin(call, engine, "deployableDetails", map[string]any{"accountId": "self", "siteId": "shop"})
			if err != nil || (page["reportPlacements"] != nil) != c.sees {
				t.Errorf("%s has on the website's page %v, %v", c.who, page["reportPlacements"], err)
			}
		}
		if _, _, err := p.authorizedReport(call, "self", "foreign", "production"); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("%s asks for the sales of another account's website: %v", c.who, err)
		}
	}
	// A badge has none, whosever it is.
	for who, role := range map[string]auth.Role{discoverytest.Person: auth.RoleOwner, "trusted": auth.RoleManager, "both": auth.RoleMember} {
		badge := discoverytest.CallOf(who, role, "self", map[string]any{"class": "badge"})
		if _, _, err := p.authorizedReport(badge, "self", "shop", "production"); !errors.Is(err, memql.ErrCapabilityNotHeld) || p.CanReport(badge, "self", "shop", "production") {
			t.Errorf("a badge of %s asks for the sales: %v", who, err)
		}
		if page, err := discoverytest.Builtin(badge, engine, "deployableDetails", map[string]any{"accountId": "self", "siteId": "shop"}); page["reportPlacements"] != nil {
			t.Errorf("a badge of %s has on the website's page %v, %v", who, page["reportPlacements"], err)
		}
	}
	discoverytest.NeverRefused(t, "the sales", discoverytest.CallOf("sells", auth.RoleMember, "self", nil), func(ctx context.Context) error {
		return discoverytest.Told(ctx, func(ctx context.Context) error {
			_, _, err := p.authorizedReport(ctx, "self", "shop", "production")
			return err
		})
	})
}

// Its page stands on that of a website, and it is by license as itself: without it nobody has it, and
// with it whoever lacks its permission is told of that, also where Deployables is not there.
func TestWhoLacksTheSalesIsToldOfTheirPermission(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "", discoverytest.OnTheTeam("listed", auth.PlaceMember, "deployables/see")...)
	discoverytest.Plugin(t, engine, "packages")
	if err := engine.RegisterIntegration(&provider{engine}); err != nil {
		t.Fatal(err)
	}
	license := licensetest.Names(t)
	for _, c := range []struct {
		has  []string
		want error
	}{{nil, memql.ErrNotLicensed}, {[]string{"deployables"}, memql.ErrNotLicensed}, {[]string{"commerce"}, memql.ErrCapabilityNotHeld}} {
		license.Change(c.has...)
		if _, err := discovery.Read(discoverytest.CallOf("listed", auth.RoleMember, "self", nil), engine, "appForMe", map[string]any{"app": "commerce"}); !errors.Is(err, c.want) {
			t.Errorf("with %v: %v", c.has, err)
		}
		if discovery.Ended("commerce") {
			t.Errorf("with %v it ended", c.has)
		}
	}
	if license.Change("deployables"); !discovery.Ended("commerce") {
		t.Error("it did not end with its bundle")
	}
}
