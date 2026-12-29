package fleet

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/queue"
)

// doorTakes is how many bytes the door for assistants gives on at most. It cuts off
// what is over, and has no next page for that.
const doorTakes = 100_000

// keep gives the storage these machines in place of its own.
func (m *oneMachine) keep(machines []queue.StoredMachine) {
	stored, paired := storedRows{}, storedRows{}
	for _, machine := range machines {
		payload, _ := json.Marshal(machine)
		stored = append(stored, []driver.Value{payload, readAt.Add(-time.Second)})
		paired = append(paired, []driver.Value{machine.Agent.ID, `{"chip":"Example M1","memory":64,"system":"macOS 26.1","version":"1.2.0"}`})
	}
	m.reads = map[string]any{"SELECT m.payload,p.seen FROM fleet_machine": stored, "SELECT id,hardware FROM fleet_device": paired}
}

// manyMachines are so many of one account, by their ids. Every tenth is the caller's.
func manyMachines(count int) (all []queue.StoredMachine) {
	for i := range count {
		owner := queue.Actor{Account: "self", Person: "u3"}
		if i%10 == 9 {
			owner.Person = "u1"
		}
		all = append(all, queue.StoredMachine{Agent: queue.Agent{Account: "self", ID: fmt.Sprintf("m%03d", i)}, Owner: owner,
			Name: fmt.Sprintf("Machine %d", i), Models: []queue.Offer{{Name: "small-model", Context: 4096, Tested: true}}})
	}
	return all
}

// machinePage is one page of the list, as a person's assistant gets it.
type machinePage struct {
	ids  []string
	next string
	size int
}

func pageOf(t *testing.T, p *provider, after string) (page machinePage) {
	t.Helper()
	args := map[string]any{}
	if after != "" {
		args["after"] = after
	}
	rows, err := p.run(through(ownersCall(map[string]any{"class": "assistant"}), theOwner), "machines", args)
	if err != nil || len(rows) != 1 {
		t.Fatalf("the page after %q: %v %v", after, rows, err)
	}
	var answer struct {
		Machines []struct{ Agent queue.Agent }
		Next     string
	}
	if err := json.Unmarshal(rows[0].Payload, &answer); err != nil {
		t.Fatal(err)
	}
	for _, machine := range answer.Machines {
		page.ids = append(page.ids, machine.Agent.ID)
	}
	page.next, page.size = answer.Next, len(rows[0].Payload)
	return page
}

// More machines than one answer holds come in pages. Each machine is in one of them.
// The door for assistants has nothing to cut off, and a page is not much shorter than
// what it gives on. The first begins with the caller's own machines.
func TestALongListComesInPages(t *testing.T) { discoverytest.BothWays(t, testALongListComesInPages) }

func testALongListComesInPages(t *testing.T) {
	p, store := withOneMachine(t)
	store.keep(manyMachines(400))
	var ids []string
	first := pageOf(t, p, "")
	for page, read := first, 1; ; read++ {
		ids = append(ids, page.ids...)
		if page.size >= doorTakes || page.next != "" && page.size < doorTakes*9/10 {
			t.Errorf("page %d has %d bytes", read, page.size)
		}
		if page.next == "" {
			break
		}
		if read > 10 {
			t.Fatal("the list goes on without an end")
		}
		page = pageOf(t, p, page.next)
	}
	if once := len(slices.Compact(slices.Sorted(slices.Values(ids)))); len(ids) != 400 || once != 400 {
		t.Errorf("the pages have %d machines, %d of them once, want 400", len(ids), once)
	}
	for i := range 40 {
		if want := fmt.Sprintf("m%03d", i*10+9); ids[i] != want {
			t.Fatalf("the machine at %d is %s, want the caller's own %s", i, ids[i], want)
		}
	}
	// A list that ends exactly with a page has no empty one after it.
	store.keep(slices.DeleteFunc(manyMachines(400), func(m queue.StoredMachine) bool { return !slices.Contains(first.ids, m.Agent.ID) }))
	if whole := pageOf(t, p, ""); whole.next != "" || !slices.Equal(whole.ids, first.ids) {
		t.Errorf("the machines of one page alone are %d, and the next page is %q", len(whole.ids), whole.next)
	}
}

// What is added, removed or gets another name while somebody reads page after page
// changes nothing for the others: each of them is there once, also when the one a page
// ended with is gone.
func TestPagesHoldWhileMachinesComeAndGo(t *testing.T) {
	discoverytest.BothWays(t, testPagesHoldWhileMachinesComeAndGo)
}

func testPagesHoldWhileMachinesComeAndGo(t *testing.T) {
	p, store := withOneMachine(t)
	machines := manyMachines(200)
	store.keep(machines)
	first := pageOf(t, p, "")
	last := first.ids[len(first.ids)-1]
	for i := range machines {
		machines[i].Name = "Another name"
		machines[i].Revoked = machines[i].Agent.ID == last
	}
	// One that would stand before the end of the first page, and one behind it.
	for _, id := range []string{"a", "z"} {
		added := machines[0]
		added.Agent.ID = id
		machines = append(machines, added)
	}
	store.keep(machines)
	second := pageOf(t, p, first.next)
	all := slices.Concat(first.ids, second.ids)
	if once := len(slices.Compact(slices.Sorted(slices.Values(all)))); second.next != "" || len(all) != 201 || once != 201 || slices.Contains(second.ids, last) || !slices.Contains(second.ids, "z") {
		t.Errorf("the pages have %d machines, %d of them once, want 201 and no third page after %q", len(all), once, second.next)
	}
}

// A marker that no page gave is refused before anything is read. It is not taken for a
// list that has ended.
func TestTheListRefusesWhatIsNoMarker(t *testing.T) {
	p, store := withOneMachine(t)
	for _, after := range []any{"", "m1", "mine", "mine.", ".m1", "theirs.m1", "mine.m 1", "Mine.m1", 7, nil, []any{"mine.m1"}} {
		if rows, err := p.run(ownersCall(nil), "machines", map[string]any{"after": after}); rows != nil || !errors.Is(err, memql.ErrInvalidArgument) || store.opened != 0 {
			t.Errorf("after %v: %v, %v, with the storage opened %d times", after, rows, err, store.opened)
		}
	}
}

// The catalogue says how to get the next page.
func TestTheNextPageIsOffered(t *testing.T) {
	if read := fleetsMarks(t)["fleetMachines.list"].Offered.Read; read.Next != "next" || read.After != "after" {
		t.Errorf("the list of machines goes on with %q after %q", read.Next, read.After)
	}
}
