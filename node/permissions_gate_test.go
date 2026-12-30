package main

// permissions_gate_test.go -- what each right of the apps is called, who it is
// for, whether it is money and in which instances its app is on, written down a
// second time. It needs no database: it reads declarations.
//
// The Engine holds the declarations to what the apps ask for. It cannot tell
// whether a permission is for the right people or is money, or whether an app is
// core. So each is a decision, made in two places: in the app and here.

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestEveryAppSaysItsPermissions(t *testing.T) {
	engine := discoverytest.Instance(t, auth.RoleOwner, false, "")
	if err := engine.CheckAppPermissions(); err != nil {
		t.Errorf("no node would start:\n%v", err)
	}

	// The list is of the apps of this repository and of the Engine.
	elsewhere := appsFromElsewhere(t, repository)
	declared := map[string]auth.AppPermissions{}
	for _, app := range auth.Permissions() {
		if !elsewhere[app.App] {
			declared[app.App] = app
		}
	}

	read := func(resource string) auth.VerbResource {
		return auth.VerbResource{Verb: auth.VerbRead, Resource: resource}
	}
	execute := func(resource string) auth.VerbResource {
		return auth.VerbResource{Verb: auth.VerbExecute, Resource: resource}
	}
	permission := func(id, says string, who auth.PermissionFor, money auth.MoneyAnswer, needs string, opens ...auth.VerbResource) auth.Permission {
		return auth.Permission{ID: id, Says: says, For: who, Money: money, Needs: needs, Opens: opens}
	}
	const (
		team, everybody, ownerAndManager, owner = auth.ForTeam, auth.ForEverybody, auth.ForOwnerAndManager, auth.ForOwner
		notMoney, money                         = auth.NotMoney, auth.IsMoney
	)
	want := map[string]auth.AppPermissions{}
	says := func(app string, offer auth.Offer, permissions ...auth.Permission) {
		want[app] = auth.AppPermissions{App: app, Offer: offer, Permissions: permissions}
	}

	// The Engine's own.
	says("accounts", auth.Core,
		permission("keep", "Look after records without an account", owner, notMoney, "",
			execute("app:accounts/inventory"), execute("app:accounts/move"), execute("app:accounts/placement"), read("app:accounts/placement")))
	says("settings", auth.Core,
		permission("language", "See which language features this instance has", ownerAndManager, notMoney, "", read("app:settings/language")),
		permission("automations", "See the automations", team, notMoney, "", read("app:cluster/automations")))

	says("branding", auth.Core,
		permission("see", "See the look", team, notMoney, "", read("app:branding")),
		permission("change", "Change the look", team, notMoney, "see", execute("app:branding/manage")))
	says("campaigns", auth.Licensed,
		permission("see", "See newsletters and results", team, notMoney, "", read("app:campaigns")),
		permission("people", "See who gets them", team, notMoney, "see", read("app:campaigns/people")),
		permission("write", "Write and edit", team, notMoney, "see", execute("app:campaigns/write")),
		permission("send", "Send, and switch series on or off", team, notMoney, "see", execute("app:campaigns/send")),
		permission("set-up", "Set up sending", team, notMoney, "see", execute("app:campaigns/set-up")),
		permission("link-key", "The key for links in emails", ownerAndManager, notMoney, "see", execute("app:campaigns/link-key")))
	says("commerce", auth.Licensed,
		permission("sales", "See the sales", team, money, "", execute("app:deployables/sales")))
	says("deployables", auth.Licensed,
		permission("see", "See websites and apps", team, notMoney, "", read("app:deployables"), execute("app:deployables/health")),
		permission("build", "Build and try", team, notMoney, "see", execute("app:deployables/deploy"), execute("app:deployables/preview")),
		permission("publish", "Put live", team, notMoney, "see", execute("app:deployables/publish")),
		permission("domains", "Web addresses", team, notMoney, "see", execute("app:deployables/domains")),
		permission("access", "Access codes", team, notMoney, "see", execute("app:deployables/access")),
		permission("store", "Connect a store", team, notMoney, "see", execute("app:deployables/store")),
		permission("archive", "Archive", team, notMoney, "see", execute("app:deployables/retire")))
	says("email", auth.Core,
		permission("connection", "The connection for mail", ownerAndManager, notMoney, "", execute("app:email/connection")))
	says("fleet", auth.Licensed,
		permission("see", "See the computers", team, notMoney, "", read("app:fleet")),
		permission("use", "Use the models", team, notMoney, "", execute("app:fleet/inference")),
		permission("add", "Add own computers", team, notMoney, "see", execute("app:fleet/machines")),
		permission("lend", "Lend own computers", team, notMoney, "see", execute("app:fleet/lend")),
		permission("manage", "Look after everybody's computers", team, notMoney, "see", execute("app:fleet/manage")))
	says("interface", auth.Core,
		permission("use", "Use the apps", everybody, notMoney, "", read("app:interface"), execute("app:interface")),
		permission("instance", "See which apps this instance has", ownerAndManager, notMoney, "", read("app:interface/instance")))
	says("people", auth.Core,
		permission("see", "See who is on the team", everybody, notMoney, "", read("app:people")),
		permission("manage", "Add, change and remove people", ownerAndManager, notMoney, "see", execute("app:people/manage")))
	says("pipelines", auth.Licensed,
		permission("see", "See sources and builds", team, notMoney, "", read("app:pipelines")),
		permission("connect", "Connect a repository", team, notMoney, "see", execute("app:pipelines/repositories")))
	says("reviews", auth.Licensed,
		permission("decide", "See and decide about reviews", team, notMoney, "", execute("app:deployables/reviews")))
	says("wholesale", auth.Licensed,
		permission("see", "See applications", team, notMoney, "", read("app:wholesale")),
		permission("decide", "Decide about applications", team, notMoney, "see", execute("app:deployables/wholesale")),
		permission("reveal", "Open a sealed tax number", team, notMoney, "see", execute("app:wholesale/reveal")),
		permission("set-up", "Set up wholesale", team, notMoney, "see", execute("app:wholesale/manage")))
	says("work", auth.Core,
		permission("see", "See what was done for you", everybody, notMoney, "", read("app:work")))

	apps := slices.Concat(slices.Collect(maps.Keys(want)), slices.Collect(maps.Keys(declared)))
	slices.Sort(apps)
	for _, app := range slices.Compact(apps) {
		if !reflect.DeepEqual(declared[app], want[app]) {
			t.Errorf("%s declares\n%+v\nand the list here says\n%+v", app, declared[app], want[app])
		}
	}

	// What must not change without somebody having meant it.
	ids := func(is func(auth.Permission) bool) (ids []string) {
		for _, app := range slices.Sorted(maps.Keys(declared)) {
			for _, p := range declared[app].Permissions {
				if is(p) {
					ids = append(ids, app+"/"+p.ID)
				}
			}
		}
		return ids
	}
	var licensed []string
	for _, app := range slices.Sorted(maps.Keys(declared)) {
		if declared[app].Offer == auth.Licensed {
			licensed = append(licensed, app)
		}
	}
	for what, c := range map[string]struct{ got, want []string }{
		"money": {ids(func(p auth.Permission) bool { return p.Money == money }), []string{"commerce/sales"}},
		"never the team's but the Owner's and Manager's": {ids(func(p auth.Permission) bool { return p.For == ownerAndManager }),
			[]string{"campaigns/link-key", "email/connection", "interface/instance", "people/manage", "settings/language"}},
		"licensed apps": {licensed, []string{"campaigns", "commerce", "deployables", "fleet", "pipelines", "reviews", "wholesale"}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s: %q, want %q", what, c.got, c.want)
		}
	}
}
