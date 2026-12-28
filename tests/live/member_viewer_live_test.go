//go:build live

package live

// member_viewer_live_test.go -- what a member and a viewer read and do in People, Fleet and
// Deployables, beside the owner of the company, on running nodes and through the door that
// the page and an assistant come in by. Each reads what is theirs, and does what their role
// allows. Whatever a member or a viewer tries with what is the owner's is refused.

import (
	"context"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMemberAndViewerLive(t *testing.T) {
	signIn, api, sites := os.Getenv("LIVE_SIGNIN_HTTP"), os.Getenv("LIVE_API_STREAM"), os.Getenv("LIVE_SITES_HTTP")
	if signIn == "" || api == "" || sites == "" {
		t.Fatal("run this through `make test-live`, which starts the nodes and names them")
	}
	logs := scriptLogs(t)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	const mia, vera, website, called = "mia-both", "vera-both", "both-read-this", "Both of them"
	person := instanceOwner(t, ctx, signIn)
	person.connect(t, ctx, api)
	addWebsite(t, ctx, person, "self", website)
	machine := pairMachine(t, ctx, person, sites, "Back office")
	open := func(p *livePerson) atDoor {
		t.Helper()
		access, _ := connectAssistant(t, ctx, p)
		return atDoor{openDoor(t, ctx, access), p}
	}
	joins := func(id, role, inCompany string) *livePerson {
		t.Helper()
		p := enrolAs(t, ctx, signIn, person, id, role)
		giveRole(t, ctx, person, id, inCompany)
		p.signIn(t, ctx, signIn, id)
		p.connect(t, ctx, api)
		return p
	}
	miaHerself := joins(mia, "user", "member")
	owner, member, viewer := open(person), open(miaHerself), open(joins(vera, "viewer", "viewer"))
	everybody := []struct {
		name string
		atDoor
	}{{"the owner", owner}, {"a member", member}, {"a viewer", viewer}}

	owner.presses(t, ctx, "people", "peopleGroupCreate.create", "", fm{"name": called})
	groups := owner.rows(t, ctx, "people", "peopleGroups.list")
	at := slices.IndexFunc(groups, func(row pageRow) bool { return row.Fields["name"] == called })
	if at < 0 {
		t.Fatalf("the new group is not in %v", groups)
	}
	group := groups[at].ID
	owner.presses(t, ctx, "people", "peopleGroupAdd.add", group, fm{"person": mia})

	// finds is what somebody finds of one record in a list, or why they get no list.
	const there, others, nothing, no = "there", "only others", "nothing", "not_allowed"
	finds := func(d atDoor, app, task, record string) string {
		t.Helper()
		var told struct{ Rows []pageRow }
		if refused := d.ask(t, ctx, "read_data", fm{"app": app, "task": task}, &told); refused != "" {
			return refused
		}
		switch {
		case len(told.Rows) == 0:
			return nothing
		case record == "" || slices.ContainsFunc(told.Rows, func(row pageRow) bool { return row.ID == record }):
			return there
		}
		return others
	}
	t.Run("each reads what is theirs", func(t *testing.T) {
		for range 2 {
			for _, list := range []struct{ app, task, record, member, viewer string }{
				{"people", "peopleList.list", mia, nothing, nothing},
				{"people", "peopleGroups.list", group, nothing, nothing},
				{"people", "peopleRoles.list", "admin", nothing, nothing},
				{"fleet", "fleetMachines.list", machine, nothing, no},
				{"fleet", "fleetRecipients.list", "group." + group, no, no},
				{"fleet", "fleetModels.list", "small", no, no},
				{"fleet", "fleetExpected.status", "", there, no},
				{"fleet", "fleetChanges.wait", "", there, no},
				{"deployables", "deployableInventory.list", website, there, there},
			} {
				for i, want := range []string{there, list.member, list.viewer} {
					if got := finds(everybody[i].atDoor, list.app, list.task, list.record); got != want {
						t.Errorf("%s finds in %s: %s, want %s", everybody[i].name, list.task, got, want)
					}
				}
			}
		}
	})

	// tries has somebody ask for each change of what is the owner's.
	type change struct {
		app, task, record, kind string
		inputs                  fm
	}
	withPeople := []change{
		{"people", "peopleGroupCreate.create", "", "", fm{"name": "Mine"}},
		{"people", "peopleGroupRename.rename", group, "group", fm{"name": "Mine"}},
		{"people", "peopleGroupArchive.archive", group, "group", nil},
		{"people", "peopleGroupAdd.add", group, "group", fm{"person": vera}},
		{"people", "peopleGroupRemove.takeOut", group, "group", fm{"person": mia}},
		{"people", "peopleSetRole.setRole", mia, "person", fm{"role": "admin"}},
		{"people", "peopleInvite.invite", "", "", fm{"email": "nina-both@example.test", "role": "viewer"}},
	}
	withMachine := func(id string) []change {
		lend := fm{"capability": "inference", "kind": "group", "who": group}
		return []change{
			{"fleet", "fleetPause.pause", id, "machine", nil},
			{"fleet", "fleetRename.rename", id, "machine", fm{"name": "Mine"}},
			{"fleet", "fleetLend.share", id, "machine", lend},
			{"fleet", "fleetUnlend.unshare", id, "machine", lend},
			{"fleet", "fleetRemove.remove", id, "machine", nil},
		}
	}
	tries := func(t *testing.T, name string, d atDoor, changes []change) {
		t.Helper()
		for _, c := range changes {
			asked := fm{"app": c.app, "task": c.task, "request": "try " + c.task, "surface": "page"}
			if c.record != "" {
				asked["record"], asked["recordType"] = c.record, c.kind
			}
			if c.inputs != nil {
				asked["inputs"] = c.inputs
			}
			// The door takes so many changes in a minute, and says when it takes the next.
			refused, wait := "try_again", struct{ RetryAfterSeconds int }{}
			for refused == "try_again" {
				if refused = d.ask(t, ctx, "run_action", asked, &wait); refused == "try_again" {
					time.Sleep(time.Duration(max(1, wait.RetryAfterSeconds)) * time.Second)
				}
			}
			if refused != no {
				t.Errorf("%s asks for %s: %q, want %s", name, c.task, refused, no)
			}
		}
	}
	// stands is everything that they tried to change, as its owner reads it.
	stands := func() []fm {
		t.Helper()
		list := []fm{owner.one(t, ctx, "people", "peopleList.list", mia), owner.one(t, ctx, "people", "peopleGroups.list", group), owner.one(t, ctx, "fleet", "fleetMachines.list", machine)}
		for _, row := range list {
			if row == nil {
				t.Fatalf("one of three is gone: %v", list)
			}
			delete(row, "seen")
		}
		return list
	}
	t.Run("neither changes what is the owner's", func(t *testing.T) {
		before := stands()
		for _, who := range everybody[1:] {
			tries(t, who.name, who.atDoor, append(withPeople, withMachine(machine)...))
			tries(t, who.name, who.atDoor, []change{{"fleet", "fleetModelUse.use", "", "", fm{"size": "small", "model": "gemma4:e4b"}}})
			var told toldApp
			who.tell(t, ctx, "describe_app", fm{"app": "deployables", "record": website}, &told)
			if len(told.Actions) != 0 || len(told.Reads) == 0 {
				t.Errorf("%s is offered %v and %v for a website", who.name, told.Reads, told.Actions)
			}
		}
		if after := stands(); !reflect.DeepEqual(before, after) {
			t.Errorf("before it was %v, and afterwards %v", before, after)
		}
	})

	t.Run("a member uses what is lent to them, and it stays the owner's", func(t *testing.T) {
		lend := fm{"capability": "inference", "kind": "group", "who": group}
		owner.presses(t, ctx, "fleet", "fleetLend.share", machine, lend)
		before := stands()
		seen := member.one(t, ctx, "fleet", "fleetMachines.list", machine)
		if seen["name"] != "Back office" || seen["mine"] != false || seen["chip"] != nil || strings.Contains(marshal(t, seen), group) {
			t.Errorf("the machine that is lent to a member is %v", seen)
		}
		if got := finds(viewer, "fleet", "fleetMachines.list", machine); got != no {
			t.Errorf("a viewer finds in the machines: %s", got)
		}
		tries(t, "a member", member, withMachine(machine))
		if after := stands(); !reflect.DeepEqual(before, after) {
			t.Errorf("before it was %v, and afterwards %v", before, after)
		}
		// What is taken back is gone with the next look.
		owner.presses(t, ctx, "fleet", "fleetUnlend.unshare", machine, lend)
		if got := finds(member, "fleet", "fleetMachines.list", machine); got != nothing {
			t.Errorf("once it is taken back, a member finds: %s", got)
		}
	})

	t.Run("a member's own machine is theirs, and nobody else's to change or lend", func(t *testing.T) {
		own := pairMachine(t, ctx, miaHerself, sites, "Laptop")
		if got := member.one(t, ctx, "fleet", "fleetMachines.list", own); got["mine"] != true || got["name"] != "Laptop" {
			t.Errorf("a member's own machine is %v", got)
		}
		member.presses(t, ctx, "fleet", "fleetRename.rename", own, fm{"name": "Travel laptop"})
		tries(t, "a member", member, withMachine(own)[2:3])
		tries(t, "the owner of the company", owner, withMachine(own)[:4])
		if got := member.one(t, ctx, "fleet", "fleetMachines.list", own); got["mine"] != true || got["name"] != "Travel laptop" || got["paused"] != false {
			t.Errorf("a member's own machine is %v", got)
		}
		member.presses(t, ctx, "fleet", "fleetRemove.remove", own, nil)
		if got := member.one(t, ctx, "fleet", "fleetMachines.list", own); got != nil {
			t.Errorf("after it was removed it is listed as %v", got)
		}
	})

	t.Run("an app that is taken from somebody answers them no more, and the others still", func(t *testing.T) {
		person.mustRows(t, ctx, "grantSet", call(t, "builtin grantSet", fm{"subjectKind": "user", "subjectId": vera, "verb": "read", "resourceType": "app:deployables", "effect": "deny"}))
		for i, want := range []string{there, there, no} {
			if got := finds(everybody[i].atDoor, "deployables", "deployableInventory.list", website); got != want {
				t.Errorf("%s finds in the websites: %s, want %s", everybody[i].name, got, want)
			}
		}
	})

	// The instance is the other tests' as well.
	owner.presses(t, ctx, "fleet", "fleetRemove.remove", machine, nil)
	owner.presses(t, ctx, "people", "peopleGroupArchive.archive", group, nil)
	nothingLogged(t, logs...)
}
