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

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/queue"
)

// roles answers what each person may do by their role.
func roles(of map[string]string) func(context.Context, queue.Actor) (queue.Access, error) {
	return func(_ context.Context, a queue.Actor) (queue.Access, error) {
		return queue.Access{Role: of[a.Person]}, nil
	}
}

// A machine's owner removes it, and so does whoever manages the fleet. Nobody
// else does, also not somebody it is lent to. The words refuse whom the change
// refuses. Removing it takes its sharing, and the call it works on, with it.
func TestWhoRemovesAMachine(t *testing.T) { discoverytest.BothWays(t, testWhoRemovesAMachine) }

func testWhoRemovesAMachine(t *testing.T) {
	for person, c := range map[string]struct {
		role    string
		removes bool
		says    string
	}{
		"u1": {"user", true, `Remove your machine "studio" from the fleet.`},
		"u5": {"owner", true, `Remove "studio" from the fleet. It belongs to "Ana Diaz".`},
		"u2": {"developer", false, ""}, // it is lent to them
		"u3": {"admin", false, ""},
	} {
		p, store := withACall(t)
		p.resolve = roles(map[string]string{"u1": "user", "u2": "developer", person: c.role})
		ctx := through(callOf("v1:identity:user:"+person, map[string]any{"class": "assistant"}), "v1:identity:user:"+person)
		asked, askErr := p.run(ctx, "removeSays", map[string]any{"id": "m1"})
		if store.changed != nil {
			t.Fatalf("%s: asking changed the machine: %s", person, store.changed)
		}
		_, err := p.run(ctx, "remove", map[string]any{"id": "m1"})
		if !c.removes {
			if asked != nil || !errors.Is(askErr, memql.ErrCapabilityNotHeld) || !errors.Is(err, memql.ErrCapabilityNotHeld) || store.changed != nil {
				t.Errorf("%s: %v %v %v, and the machine is %s", person, asked, askErr, err, store.changed)
			}
			continue
		}
		var w words
		var machine queue.StoredMachine
		if err != nil || askErr != nil || json.Unmarshal(asked[0].Payload, &w) != nil || w.Says != c.says || json.Unmarshal(store.changed, &machine) != nil || !machine.Revoked || !reflect.DeepEqual(machine.Share, queue.Share{}) {
			t.Errorf("%s: %v %v %q, and the machine is %s", person, askErr, err, w, store.changed)
		}
		fits(t, w)
		again := "To use it again, its owner has to disconnect it there too and add it again."
		if person == "u1" {
			again = "To use it again, you have to disconnect it there too and add it again."
		}
		if want := []string{`It was added on 20 November 2025, and has "Example M1" and 64 GiB.`,
			"It gets no more work, and a job it is working on is taken back.", "Nothing is deleted on the machine itself. " + again}; !slices.Equal(w.Details, want) {
			t.Errorf("%s reads %q", person, w.Details)
		}
		if !store.shut {
			t.Errorf("%s: its key still opens the machine's routes", person)
		}
		var call queue.StoredCall
		if json.Unmarshal([]byte(store.call), &call) != nil || call.Ticket != "1" || call.Machine != (queue.Agent{}) {
			t.Errorf("%s: it still works on the call %s", person, store.call)
		}
		// It is gone, for the words and for the change.
		store.stored, store.changed = store.changed, nil
		for _, method := range []string{"removeSays", "remove"} {
			if rows, err := p.run(ctx, method, map[string]any{"id": "m1"}); rows != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) || store.changed != nil {
				t.Errorf("%s: %s a second time: %v %v", person, method, rows, err)
			}
		}
	}
}

// Whose machine it is stands in the words also when that person is gone, and no
// name makes them too long.
func TestTheWordsOfRemovingSomebodyElsesMachine(t *testing.T) {
	discoverytest.BothWays(t, testTheWordsOfRemovingSomebodyElsesMachine)
}

func testTheWordsOfRemovingSomebodyElsesMachine(t *testing.T) {
	p, store := withOneMachine(t)
	manager := callOf("v1:identity:user:u5", nil)
	for name, says := range map[string]string{
		"":                             `Remove "studio" from the fleet. It belongs to somebody who is gone.`,
		"Ana\". You only pause it. \"": `Remove "studio" from the fleet. It belongs to "Ana'. You only pause it. '".`,
	} {
		var w words
		p.people = everybody{Name: name}
		payload(t, p, manager, "removeSays", map[string]any{"id": "m1"}, &w)
		if w.Says != says {
			t.Errorf("with the owner %q: %q", name, w.Says)
		}
	}
	rename(t, store, strings.Repeat("m", 120))
	p.people = everybody{Name: strings.Repeat("Ana ", 500)}
	var w words
	payload(t, p, manager, "removeSays", map[string]any{"id": "m1"}, &w)
	fits(t, w)
	p.people = &twoPeople{failed: errors.New("no answer in time")}
	if rows, err := p.run(manager, "removeSays", map[string]any{"id": "m1"}); rows != nil || !errors.Is(err, unavailable) {
		t.Errorf("with the Engine silent: %v %v", rows, err)
	}
}

// A machine gets another name at once, from its owner and nobody else. A name
// that no machine can have is a wrong input.
func TestRenamingAMachine(t *testing.T) { discoverytest.BothWays(t, testRenamingAMachine) }

func testRenamingAMachine(t *testing.T) {
	p, store := withOneMachine(t)
	helper := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)
	for _, name := range []string{"attic", "attic", `<b>"Ana's"</b>`, "ستوديو", strings.Repeat("n", 120)} {
		var machine queue.StoredMachine
		store.changed = nil
		if _, err := p.run(helper, "rename", map[string]any{"id": "m1", "name": name}); err != nil {
			t.Errorf("%q: %v", name, err)
		}
		if store.changed != nil {
			store.stored = store.changed
		}
		if json.Unmarshal(store.stored, &machine) != nil || machine.Name != name {
			t.Errorf("%q: the machine is %s", name, store.stored)
		}
	}
	store.changed = nil
	for _, name := range []any{"", "  ", "a\nb", strings.Repeat("n", 121), nil, 5} {
		if _, err := p.run(helper, "rename", map[string]any{"id": "m1", "name": name}); !errors.Is(err, memql.ErrInvalidArgument) || store.changed != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	if _, err := p.run(callOf("v1:identity:user:u5", nil), "rename", map[string]any{"id": "m1", "name": "mine"}); !errors.Is(err, memql.ErrCapabilityNotHeld) || store.changed != nil {
		t.Errorf("a manager renames somebody's machine: %v", err)
	}
}

// Removing needs the right to machines, also for whoever manages the fleet. An
// assistant is not offered what the operation then refuses.
func TestRemovingIsOfferedToWhoeverMayDoIt(t *testing.T) {
	discoverytest.BothWays(t, testRemovingIsOfferedToWhoeverMayDoIt)
}

func testRemovingIsOfferedToWhoeverMayDoIt(t *testing.T) {
	p, store := withOneMachine(t)
	if err := p.engine.RegisterIntegration(p); err != nil {
		t.Fatal(err)
	}
	store.reads = map[string]any{"SELECT payload FROM fleet_machine": []driver.Value{store.stored}}
	for _, c := range []struct {
		person           string
		machines, manage bool
		want             bool
	}{{"u1", true, false, true}, {"u1", false, true, false}, {"u5", true, true, true}, {"u5", false, true, false}, {"u5", true, false, false}} {
		p.resolve = func(context.Context, queue.Actor) (queue.Access, error) {
			return queue.Access{Role: "user", PersonGrants: map[queue.Area]bool{queue.Machines: c.machines, queue.Manage: c.manage}}, nil
		}
		ctx := callOf("v1:identity:user:"+c.person, nil)
		facts := inspectMachine(ctx, discovery.Request{Engine: p.engine, Target: discovery.Target{ID: "m1", Kind: "machine"},
			Session: memql.DiscoverySession{Person: c.person, Account: memql.PersonAccount{AccountID: "self"}}})
		_, err := p.run(ctx, "removeSays", map[string]any{"id": "m1"})
		if got := mayRemove(ctx, discovery.Request{Facts: facts}); got != c.want || (err == nil) != c.want {
			t.Errorf("%s, with the right to machines %v and to manage %v: offered %v, asking for the words %v, want %v", c.person, c.machines, c.manage, got, err, c.want)
		}
	}
}
