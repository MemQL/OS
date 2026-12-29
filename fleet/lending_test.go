package fleet

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/queue"
)

// everyRole answers for anybody that they have a role with every right it can
// have, whatever its default.
func everyRole(role string) func(context.Context, queue.Actor) (queue.Access, error) {
	return func(context.Context, queue.Actor) (queue.Access, error) {
		return queue.Access{Role: role, PersonGrants: map[queue.Area]bool{queue.Read: true, queue.Machines: true, queue.Lend: true, queue.Inference: true, queue.Manage: true}}, nil
	}
}

// Only inference and the workbench can ever be shared, and a machine stays with
// whoever added it. The provider refuses anything else to everybody, whatever
// their role, in every operation that touches sharing. The workbench is refused
// because it is not there yet, which is another answer.
func TestNothingElseIsEverShared(t *testing.T) {
	discoverytest.BothWays(t, testNothingElseIsEverShared)
}

func testNothingElseIsEverShared(t *testing.T) {
	p, store := withOneMachine(t)
	helper := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)
	call := func(ctx context.Context, method string, change map[string]any) error {
		args := map[string]any{}
		for name, value := range asked[method] {
			args[name] = value
		}
		for name, value := range change {
			args[name] = value
		}
		store.changed = nil
		rows, err := p.run(ctx, method, args)
		if err == nil || rows != nil || store.changed != nil {
			t.Errorf("%s with %v: %v %v, and the machine is %s", method, change, rows, err, store.changed)
		}
		return err
	}
	for _, role := range []string{"owner", "developer", "admin", "user", "viewer"} {
		p.resolve = everyRole(role)
		for _, ctx := range []context.Context{ownersCall(nil), helper} {
			for _, method := range []string{"lend", "lendSays", "unlend"} {
				for _, never := range []string{"commands", "computer_use", "apps"} {
					if err := call(ctx, method, map[string]any{"capability": never}); !errors.Is(err, memql.ErrCapabilityNotHeld) {
						t.Errorf("%s %s of %s: %v", role, method, never, err)
					}
				}
				var refusal *memql.BuiltinRefusal
				if err := call(ctx, method, map[string]any{"capability": "workbench"}); !errors.As(err, &refusal) || refusal.Code != "capability_not_available" || refusal.Status != 9 {
					t.Errorf("%s %s of the workbench: %v", role, method, err)
				}
				for _, unknown := range []any{"", "Inference", "everything", nil, 1, []any{"inference"}} {
					if err := call(ctx, method, map[string]any{"capability": unknown}); !errors.Is(err, memql.ErrInvalidArgument) {
						t.Errorf("%s %s of %v: %v", role, method, unknown, err)
					}
				}
				for _, owner := range []string{"owner", "Owner", "person", "accountId"} {
					if err := call(ctx, method, map[string]any{owner: "u3"}); !errors.Is(err, memql.ErrInvalidArgument) {
						t.Errorf("%s %s with an %s: %v", role, method, owner, err)
					}
				}
			}
		}
		// The operation that replaces all sharing has no place for either.
		for _, share := range []map[string]any{
			{"People": []string{"u3"}, "Owner": "u3"}, {"owner": map[string]any{"Person": "u3"}}, {"commands": []string{"u3"}}, {"capability": "commands", "people": []string{"u3"}},
		} {
			if err := call(ownersCall(nil), "share", map[string]any{"share": share}); !errors.Is(err, memql.ErrCapabilityNotHeld) {
				t.Errorf("%s shares %v: %v", role, share, err)
			}
		}
	}
	for _, method := range []string{"rename", "pause", "private", "remove"} {
		if err := call(ownersCall(nil), method, map[string]any{"owner": "u3"}); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%s with an owner: %v", method, err)
		}
	}
}

// lent is whom the machine is lent to after the last change that was stored.
func lent(t *testing.T, store *oneMachine) queue.Share {
	t.Helper()
	var machine queue.StoredMachine
	if err := json.Unmarshal(store.changed, &machine); err != nil {
		t.Fatalf("nothing was stored: %v", err)
	}
	if machine.Owner != (queue.Actor{Account: "self", Person: "u1"}) {
		t.Fatalf("the machine is now %+v's", machine.Owner)
	}
	return machine.Share
}

// A person or a group is added to those who have the machine already, and one of
// them is taken away and leaves the others. A second time is done and changes nothing.
func TestSharingChangesOneAtATime(t *testing.T) {
	discoverytest.BothWays(t, testSharingChangesOneAtATime)
}

func testSharingChangesOneAtATime(t *testing.T) {
	p, store := withOneMachine(t)
	helper := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)
	one := func(method, kind, who string) (queue.Share, error) {
		t.Helper()
		store.changed = nil
		args := map[string]any{"id": "m1", "capability": "inference", "kind": kind}
		if who != "" {
			args["who"] = who
		}
		if _, err := p.run(helper, method, args); err != nil {
			return queue.Share{}, err
		}
		share := lent(t, store)
		store.stored = store.changed
		if _, err := p.run(helper, method, args); err != nil || store.changed != nil {
			t.Errorf("%s %s %s a second time: %v, %s", method, kind, who, err, store.changed)
		}
		return share, nil
	}
	for _, step := range []struct {
		method, kind, who string
		want              queue.Share
	}{
		{"lend", "person", "u3", queue.Share{People: []string{"u2", "u3"}}},
		{"lend", "group", "g1", queue.Share{People: []string{"u2", "u3"}, Groups: []string{"g1"}}},
		{"unlend", "person", "u2", queue.Share{People: []string{"u3"}, Groups: []string{"g1"}}},
	} {
		if auth.PlacesDecide() { // nothing is lent to a group there
			if step.want.Groups = nil; step.kind == "group" {
				continue
			}
		}
		if got, err := one(step.method, step.kind, step.who); err != nil || !reflect.DeepEqual(got, step.want) {
			t.Errorf("%s %s %s: %+v %v, want %+v", step.method, step.kind, step.who, got, err, step.want)
		}
	}
	// What another operation shared with everyone is taken back here, and an
	// entry whose person or group is gone goes like any other.
	var machine queue.StoredMachine
	if err := json.Unmarshal(store.stored, &machine); err != nil {
		t.Fatal(err)
	}
	machine.Share = queue.Share{Everyone: true, People: []string{"gone"}, Groups: []string{"archived"}}
	if auth.PlacesDecide() {
		machine.Share.Groups = nil
	}
	store.stored, _ = json.Marshal(machine)
	for _, step := range []struct {
		kind, who string
		want      queue.Share
	}{
		{"everyone", "", queue.Share{People: []string{"gone"}, Groups: []string{"archived"}}},
		{"person", "gone", queue.Share{People: []string{}, Groups: []string{"archived"}}},
		{"group", "archived", queue.Share{People: []string{}, Groups: []string{}}},
	} {
		if auth.PlacesDecide() {
			if step.want.Groups = nil; step.kind == "group" {
				continue
			}
		}
		if got, err := one("unlend", step.kind, step.who); err != nil || !reflect.DeepEqual(got, step.want) {
			t.Errorf("taking back %s %s: %+v %v, want %+v", step.kind, step.who, got, err, step.want)
		}
	}
}

// A machine is lent only to somebody whom the Engine shows its owner in the
// account. Whether an id is nobody's, another account's or their own is one
// answer. Nothing is changed, and the words say no more than the change.
func TestAMachineIsLentOnlyWithinTheAccount(t *testing.T) {
	discoverytest.BothWays(t, testAMachineIsLentOnlyWithinTheAccount)
}

func testAMachineIsLentOnlyWithinTheAccount(t *testing.T) {
	p, store := withOneMachine(t)
	people := p.people.(*twoPeople)
	refused := func(ctx context.Context, what string, args map[string]any, want error) {
		t.Helper()
		for _, method := range []string{"lend", "lendSays"} {
			store.changed = nil
			if rows, err := p.run(ctx, method, args); rows != nil || !errors.Is(err, want) || store.changed != nil {
				t.Errorf("%s: %s: %v %v, and the machine is %s", what, method, rows, err, store.changed)
			}
		}
	}
	to := func(kind, who string) map[string]any {
		return map[string]any{"id": "m1", "capability": "inference", "kind": kind, "who": who}
	}
	refused(ownersCall(nil), "nobody's id", to("person", "u9"), memql.ErrInvalidArgument)
	refused(ownersCall(nil), "a group's id as a person's", to("person", "g1"), memql.ErrInvalidArgument)
	refused(ownersCall(nil), "no id", to("person", ""), memql.ErrInvalidArgument)
	refused(ownersCall(nil), "everyone", to("everyone", "everyone"), memql.ErrInvalidArgument)
	refused(ownersCall(nil), "the owner", to("person", "u1"), memql.ErrCapabilityNotHeld)
	refused(ownersCall(nil), "a machine that is not there", map[string]any{"id": "m2", "capability": "inference", "kind": "person", "who": "u3"}, memql.ErrCapabilityNotHeld)
	people.hidden = true
	refused(ownersCall(nil), "with the people out of sight", to("person", "u3"), memql.ErrInvalidArgument)
	people.hidden, people.failed = false, errors.New("no answer in time")
	refused(ownersCall(nil), "with the Engine silent", to("person", "u3"), unavailable)
	// Whoever may not lend this machine is refused before the Engine is asked for
	// anybody: a manager of the fleet, and its owner without the right to lend.
	people.failed, people.asked = nil, 0
	refused(callOf("v1:identity:user:u5", nil), "a manager", to("person", "u3"), memql.ErrCapabilityNotHeld)
	p.resolve = func(context.Context, queue.Actor) (queue.Access, error) { return queue.Access{Role: "admin"}, nil }
	refused(ownersCall(nil), "without the right to lend", to("person", "u3"), memql.ErrCapabilityNotHeld)
	if people.asked != 0 {
		t.Errorf("the Engine was asked %d times for them", people.asked)
	}
	store.changed = nil
	if _, err := p.run(callOf("v1:identity:user:u5", nil), "unlend", to("person", "u2")); !errors.Is(err, memql.ErrCapabilityNotHeld) || store.changed != nil {
		t.Errorf("somebody else takes back a share: %v, %s", err, store.changed)
	}
	// Losing the right between the question and the change counts.
	reads := 0
	p.resolve = func(_ context.Context, a queue.Actor) (queue.Access, error) {
		if reads++; reads > 1 {
			return queue.Access{Role: "admin"}, nil
		}
		return queue.Access{Role: "owner"}, nil
	}
	if _, err := p.run(ownersCall(nil), "lend", to("person", "u3")); !errors.Is(err, memql.ErrCapabilityNotHeld) || store.changed != nil || reads < 2 {
		t.Errorf("the right was lost in between: %v, %s", err, store.changed)
	}
}

// The words of a touch are of the machine and the person or group that the
// change will act on, and they change nothing. No name, however it is made,
// makes them longer than a person is shown, or leaves the machine out.
func TestTheWordsOfSharing(t *testing.T) {
	discoverytest.BothWays(t, testTheWordsOfSharing)
}

func testTheWordsOfSharing(t *testing.T) {
	p, store := withOneMachine(t)
	helper := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)
	ask := func(kind, who string) words {
		t.Helper()
		var w words
		store.changed = nil
		payload(t, p, helper, "lendSays", map[string]any{"id": "m1", "capability": "inference", "kind": kind, "who": who}, &w)
		if store.changed != nil {
			t.Fatalf("asking changed the machine: %s", store.changed)
		}
		fits(t, w)
		return w
	}
	if got, want := ask("person", "u3"), (words{`Let "Ben Ito" use inference on "studio".`, []string{`It was added on 20 November 2025, and has "Example M1" and 64 GiB.`, `This is "ben@example.test".`, "No app uses shared machines yet. When one does, their requests run here. You can take this back at any time."}}); !reflect.DeepEqual(got, want) {
		t.Errorf("for a person: %q", got)
	}
	if auth.PlacesDecide() {
		// Nothing is lent to a group there.
	} else if got, want := ask("group", "g1"), (words{`Let the group "Studio" use inference on "studio".`, []string{`It was added on 20 November 2025, and has "Example M1" and 64 GiB.`, "The group has 2 people now, and whoever joins it later can use it too.", "No app uses shared machines yet. When one does, their requests run here. You can take this back at any time."}}); !reflect.DeepEqual(got, want) {
		t.Errorf("for a group: %q", got)
	}
	// Whoever shares hears of it before they do, from their assistant too.
	if lend := fleetsMarks(t)["fleetLend.share"]; !strings.HasSuffix(lend.Effect, " No app uses shared machines yet.") {
		t.Errorf("an assistant is told of sharing: %q", lend.Effect)
	}
	machine := strings.Repeat("m", 60) + strings.Repeat("n", 60)
	rename(t, store, machine)
	ben := everybody{Kind: queue.Person, who: "u3", Name: strings.Repeat("long ", 200) + "end\u202e\" on nothing", Detail: strings.Repeat("x", 300) + "@example.test"}
	p.people = ben
	got := ask("person", "u3")
	if !strings.HasPrefix(got.Says, `Let "long long`) || !strings.Contains(got.Says, `end' on nothing" use inference on "mmm`) || !strings.HasSuffix(got.Says, `nnn".`) || !strings.HasSuffix(got.Details[1], `@example.test".`) {
		t.Errorf("with long names: %q", got)
	}
	ben.notShown = true
	p.people = ben
	if marked := ask("person", "u3"); marked.Says != got.Says+" "+discovery.AddressNotShown || !strings.HasPrefix(marked.Details[1], `The address is "xxx`) {
		t.Errorf("with long names, by a link: %q", marked)
	}
}

// Whoever has the link of an invitation is let in, so their address and their name can be
// somebody else's. Whoever lends to that one person reads it, and nowhere that the address
// says who they are. A group is lent to as a whole, whoever is in it.
func TestTheWordsSayWhoseAddressNobodyHasShown(t *testing.T) {
	discoverytest.BothWays(t, testTheWordsSayWhoseAddressNobodyHasShown)
}

func testTheWordsSayWhoseAddressNobodyHasShown(t *testing.T) {
	p, _ := withOneMachine(t)
	p.people = namesakes{{Kind: queue.Person, who: "u3", Name: "Ben Ito", Detail: "ben@example.test", notShown: true}, {Kind: queue.Person, who: "u4", Name: "Ben Ito", Detail: "ito@example.test"}, {Kind: queue.Group, who: "g1", Name: "Studio", Detail: "2 people"}}
	const byALink = "They came in by a link, and nobody has shown that the address is theirs, so it could be somebody else."
	for _, c := range []struct{ kind, who, says, about string }{
		{"person", "u3", `Let "Ben Ito" use inference on "studio". ` + byALink, `The address is "ben@example.test".`},
		{"person", "u4", `Let "Ben Ito" use inference on "studio".`, `This is "ito@example.test".`},
		{"group", "g1", `Let the group "Studio" use inference on "studio".`, "The group has 2 people now, and whoever joins it later can use it too."},
	} {
		if c.kind == "group" && auth.PlacesDecide() {
			continue // nothing is lent to one there
		}
		var w words
		payload(t, p, ownersCall(nil), "lendSays", map[string]any{"id": "m1", "capability": "inference", "kind": c.kind, "who": c.who}, &w)
		if w.Says != c.says || len(w.Details) != 3 || w.Details[1] != c.about {
			t.Errorf("%s %s: %q", c.kind, c.who, w)
		}
		fits(t, w)
	}
}

// Whatever looks like the end of a name is not in one: of a machine, of its owner and of
// whoever it is lent to.
func TestNoNameEndsEarlyInTheWords(t *testing.T) {
	discoverytest.BothWays(t, testNoNameEndsEarlyInTheWords)
}

func testNoNameEndsEarlyInTheWords(t *testing.T) {
	p, store := withOneMachine(t)
	for _, like := range `ʺ˝ˮ״″‶〃〝〞〟「“”«»❝❞"` {
		name := "Mia" + string(like) + " use inference on " + string(like) + "Old Mac"
		rename(t, store, name)
		kind, a := queue.Group, "the group "
		if auth.PlacesDecide() {
			kind, a = queue.Person, ""
		}
		p.people = everybody{Kind: kind, who: "g1", Name: name, Detail: "2 people"}
		const reads = `"Mia' use inference on 'Old Mac"`
		for _, c := range []struct {
			ctx    context.Context
			method string
			args   map[string]any
			says   string
		}{
			{ownersCall(nil), "lendSays", map[string]any{"id": "m1", "capability": "inference", "kind": string(kind), "who": "g1"}, "Let " + a + reads + " use inference on " + reads + "."},
			{callOf("v1:identity:user:u5", nil), "removeSays", map[string]any{"id": "m1"}, "Remove " + reads + " from the fleet. It belongs to " + reads + "."},
		} {
			var w words
			if payload(t, p, c.ctx, c.method, c.args, &w); w.Says != c.says {
				t.Errorf("%s with %U: %s", c.method, like, w.Says)
			}
		}
	}
}

// People keeps the names of groups to 100 characters and shows them whole. Cut here, two of
// them could look the same to whoever lends.
func TestTheNameOfAGroupIsShownWhole(t *testing.T) {
	discoverytest.RolesDecide(t)
	p, store := withOneMachine(t)
	rename(t, store, strings.Repeat("m", 120))
	early, late := strings.Repeat("a", 45)+"early"+strings.Repeat("b", 50), strings.Repeat("a", 45)+"later"+strings.Repeat("b", 50)
	p.people = namesakes{{Kind: queue.Group, who: "g1", Name: early, Detail: "2 people"}, {Kind: queue.Group, who: "g2", Name: late, Detail: "1 person"}}
	for who, name := range map[string]string{"g1": early, "g2": late} {
		var w words
		payload(t, p, ownersCall(nil), "lendSays", map[string]any{"id": "m1", "capability": "inference", "kind": "group", "who": who}, &w)
		if fits(t, w); !strings.HasPrefix(w.Says, `Let the group "`+name+`" use inference on "mmm`) || strings.HasPrefix(w.Details[1], "Another group") {
			t.Errorf("%s: %q", who, w)
		}
	}
}

// Each thing that can be lent is lent by its own name, also one that Fleet does
// not have yet: the words are of what was asked for, never of what is usual.
func TestTheWordsNameWhatIsLent(t *testing.T) { discoverytest.BothWays(t, testTheWordsNameWhatIsLent) }

func testTheWordsNameWhatIsLent(t *testing.T) {
	was := slices.Clone(capabilities)
	t.Cleanup(func() { capabilities = was })
	for i, c := range was {
		if !c.Shareable {
			continue
		}
		capabilities[i].Exists = true
		p, _ := withOneMachine(t)
		var w words
		payload(t, p, ownersCall(nil), "lendSays", map[string]any{"id": "m1", "capability": c.ID, "kind": "person", "who": "u3"}, &w)
		if want := `Let "Ben Ito" use ` + c.ID + ` on "studio".`; w.Says != want {
			t.Errorf("%s: %q, want %q", c.ID, w.Says, want)
		}
	}
}

// A machine gets another name without a touch, so its name alone could have the
// person approve another machine than they think. The words hold what no new
// name changes, and say when even that is the same for two machines. What a
// machine said of itself does not make them too long.
func TestTheWordsTellMachinesApart(t *testing.T) {
	discoverytest.BothWays(t, testTheWordsTellMachinesApart)
}

func testTheWordsTellMachinesApart(t *testing.T) {
	p, store := withOneMachine(t)
	p.people = namesakes{{Kind: queue.Group, who: "g1", Name: "Studio", Detail: "2 people"}, {Kind: queue.Group, who: "g2", Name: "Studio", Detail: "1 person"}}
	asks := map[string]map[string]any{"lendSays": {"id": "m1", "capability": "inference", "kind": "group", "who": "g2"}, "removeSays": {"id": "m1"}}
	who := "Another group has this name. This one has 1 person now, and whoever joins it later can use it too."
	if auth.PlacesDecide() {
		p.people = namesakes{{Kind: queue.Person, who: "u3", Name: "Ben Ito", Detail: "ben@example.test"}}
		asks["lendSays"]["kind"], asks["lendSays"]["who"], who = "person", "u3", `This is "ben@example.test".`
	}
	long := strings.Repeat("c", 100)
	for _, c := range []struct{ said, line string }{
		{`{"chip":"Example M1","memory":64,"added":"2026-01-02T03:04:05Z"}`, `It was added on 2 January 2026, and has "Example M1" and 64 GiB.`},
		{`{"chip":"Example M1","memory":64}`, `It has "Example M1" and 64 GiB.`},
		{`{"chip":"Example M1"}`, `It has "Example M1".`},
		{`{"system":"Example OS 1","memory":64}`, `It has "Example OS 1" and 64 GiB.`},
		{`{"memory":64}`, `It has 64 GiB.`},
		{`{"added":"2026-01-02T03:04:05Z"}`, `It was added on 2 January 2026.`},
		{`{}`, `Only its name tells it from another machine.`},
		{`{"chip":"` + long + `","memory":9999,"added":"2026-09-24T03:04:05Z"}`, `It was added on 24 September 2026, and has "` + long[:30] + "…" + long[:29] + `" and 9999 GiB.`},
		{`{"chip":"Example M1","memory":9223372036854775807}`, `It has "Example M1".`},
	} {
		for _, other := range []struct{ name, said, line string }{
			{"", "", ""},
			{"attic", `{"chip":"Other M9"}`, ""},
			{"studio", `{"chip":"Other M9"}`, "Another machine has the same name."},
			{"attic", c.said, "Another machine differs from it in its name alone."},
			{"studio", c.said, "Another machine has the same name, and nothing here tells the two apart."},
		} {
			store.second = other.name
			store.reads = map[string]any{"SELECT id,hardware FROM fleet_device": storedRows{{"m1", c.said}, {"m2", other.said}}}
			if other.name == "" {
				store.reads = map[string]any{"SELECT id,hardware FROM fleet_device": []driver.Value{"m1", c.said}}
			}
			for method, args := range asks {
				var w words
				payload(t, p, ownersCall(nil), method, args, &w)
				fits(t, w)
				next := 1
				if other.line != "" {
					next = 2
				}
				if w.Details[0] != c.line || next == 2 && w.Details[1] != other.line || strings.HasPrefix(w.Details[next], "Another machine") {
					t.Errorf("%s of %s beside %q: %q", method, c.said, other, w)
				}
				if method == "lendSays" && w.Details[next] != who {
					t.Errorf("of whom it is for: %q", w)
				}
			}
		}
	}
}

// Whoever has a machine renamed first, so that the person takes it for another
// one, still has them read which it is.
func TestANewNameDoesNotHideAMachine(t *testing.T) {
	discoverytest.BothWays(t, testANewNameDoesNotHideAMachine)
}

func testANewNameDoesNotHideAMachine(t *testing.T) {
	p, store := withOneMachine(t)
	helper := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)
	var before, after words
	payload(t, p, helper, "removeSays", map[string]any{"id": "m1"}, &before)
	if _, err := p.run(helper, "rename", map[string]any{"id": "m1", "name": "old laptop"}); err != nil {
		t.Fatal(err)
	}
	store.stored = store.changed
	payload(t, p, helper, "removeSays", map[string]any{"id": "m1"}, &after)
	if after.Says != `Remove your machine "old laptop" from the fleet.` || !strings.Contains(after.Details[0], "Example M1") || !slices.Equal(after.Details, before.Details) {
		t.Errorf("before %q, after %q", before, after)
	}
}

// Of a machine that somebody else lends them, a person learns no hardware, so
// the words do not say that it is like their own.
func TestTheWordsKeepWhatOthersHave(t *testing.T) {
	discoverytest.BothWays(t, testTheWordsKeepWhatOthersHave)
}

func testTheWordsKeepWhatOthersHave(t *testing.T) {
	p, store := withOneMachine(t)
	p.resolve = roles(map[string]string{"u1": "developer", "u9": "developer"})
	store.lent = "u9"
	said := `{"chip":"Example M1","memory":64}`
	store.reads = map[string]any{"SELECT id,hardware FROM fleet_device": storedRows{{"m1", said}, {"m2", said}}}
	for name, line := range map[string]string{"attic": `This is "ben@example.test".`, "studio": "Another machine has the same name."} {
		var w words
		store.second = name
		payload(t, p, ownersCall(nil), "lendSays", map[string]any{"id": "m1", "capability": "inference", "kind": "person", "who": "u3"}, &w)
		if w.Details[1] != line {
			t.Errorf("beside somebody else's %q: %q", name, w)
		}
	}
}

// The day a machine was added is Fleet's to say. It is kept beside what the
// machine says of itself, which has no place for it.
func TestTheDayAMachineIsAdded(t *testing.T) {
	p, store := withACall(t)
	if _, err := p.pair(t.Context(), "192.0.2.1", pairing{Code: pairingCode, Name: "attic", hardware: hardware{Chip: "Example M1", Memory: 64, Version: "1"}}); err != nil {
		t.Fatal(err)
	}
	var kept device
	if err := json.Unmarshal([]byte(store.device), &kept); err != nil || !kept.Added.Equal(readAt) || kept.Chip != "Example M1" {
		t.Errorf("kept is %s: %v", store.device, err)
	}
}

// namesakes are the recipients there are.
type namesakes []recipient

func (n namesakes) roster(context.Context, string) ([]recipient, error)      { return n, nil }
func (n namesakes) name(context.Context, queue.Kind, string) (string, error) { return "", nil }

// everybody is one recipient, whoever is asked for.
type everybody recipient

func (e everybody) roster(context.Context, string) ([]recipient, error) {
	return []recipient{recipient(e)}, nil
}
func (e everybody) name(context.Context, queue.Kind, string) (string, error) { return e.Name, nil }

func rename(t *testing.T, store *oneMachine, name string) {
	t.Helper()
	var machine queue.StoredMachine
	if err := json.Unmarshal(store.stored, &machine); err != nil {
		t.Fatal(err)
	}
	machine.Name = name
	store.stored, _ = json.Marshal(machine)
}

// fits holds the words of a touch to what the door takes. It cuts nothing.
func fits(t *testing.T, w words) {
	t.Helper()
	if n := utf8.RuneCountInString(w.Says); n == 0 || n > 300 || len(w.Details) > 4 {
		t.Errorf("%d characters and %d details: %q", n, len(w.Details), w)
	}
	for _, line := range w.Details {
		if n := utf8.RuneCountInString(line); n == 0 || n > 120 {
			t.Errorf("a detail of %d characters: %q", n, line)
		}
	}
}
