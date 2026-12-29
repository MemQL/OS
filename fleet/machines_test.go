package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/queue"
)

// What a person may not see of a machine is null, and never left out: whom it is
// lent to is told its name, whose it is, how it is and that they can use it.
func TestWhatIsToldOfAMachineThatIsOnlyShared(t *testing.T) {
	discoverytest.BothWays(t, testWhatIsToldOfAMachineThatIsOnlyShared)
}

func testWhatIsToldOfAMachineThatIsOnlyShared(t *testing.T) {
	p, _ := withACall(t)
	list := func(person, role string) map[string]any {
		t.Helper()
		p.resolve = roles(map[string]string{"u1": "owner", "u2": "user", "u5": "owner", person: role})
		var answer map[string][]map[string]any
		payload(t, p, callOf("v1:identity:user:"+person, nil), "machines", nil, &answer)
		if len(answer["machines"]) != 1 {
			t.Fatalf("%s sees %v", person, answer)
		}
		return answer["machines"][0]
	}
	all := list("u1", "owner")
	if all["mine"] != true || all["state"] != "working" || all["memory"] != 64.0 || all["owner"] != "Ana Diaz" {
		t.Errorf("its owner sees %v", all)
	}
	for _, c := range all["capabilities"].([]any) {
		// A page shows the note as it stands, and nothing where there is none.
		c := c.(map[string]any)
		if note, there := c["note"]; !there || c["id"] == "inference" && note != "No app uses shared machines yet." || c["id"] != "inference" && note != nil {
			t.Errorf("of %v its owner is told %v (%v)", c["id"], note, there)
		}
	}
	managers := list("u5", "owner")
	if managers["mine"] != false {
		t.Errorf("a manager sees it as their own")
	}
	managers["mine"] = true
	if !reflect.DeepEqual(managers, all) {
		t.Errorf("a manager sees %v, and its owner %v", managers, all)
	}
	shared := list("u2", "user")
	for name := range all {
		if _, there := shared[name]; !there {
			t.Errorf("%q is left out", name)
		}
	}
	for name, want := range map[string]any{"name": "studio", "owner": "Ana Diaz", "mine": false, "state": "working", "online": true, "available": true, "paused": false,
		"seen": "0001-01-01T00:00:00Z", "chip": nil, "memory": nil, "system": nil, "version": nil, "models": nil,
		"capabilities": []any{map[string]any{"id": "inference", "name": "Inference", "exists": true, "shareable": true, "shares": nil, "note": "No app uses shared machines yet."}}} {
		if !reflect.DeepEqual(shared[name], want) {
			t.Errorf("somebody it is lent to is told that %s is %v, want %v", name, shared[name], want)
		}
	}
	p.resolve = func(_ context.Context, a queue.Actor) (queue.Access, error) {
		return queue.Access{Role: "owner", PersonGrants: map[queue.Area]bool{queue.Manage: false, queue.Inference: a.Person != "u2"}}, nil
	}
	var answer map[string][]map[string]any
	payload(t, p, callOf("v1:identity:user:u2", nil), "machines", nil, &answer)
	if got := answer["machines"][0]["capabilities"]; !reflect.DeepEqual(got, []any{}) {
		t.Errorf("somebody without the right to inference is told of %v", got)
	}
}

// Whoever it is lent to stands there also when the Engine has no name for them,
// so that it can be taken back. An Engine that did not answer is a failure.
func TestAShareWithSomebodyWhoIsGoneIsListed(t *testing.T) {
	discoverytest.BothWays(t, testAShareWithSomebodyWhoIsGoneIsListed)
}

func testAShareWithSomebodyWhoIsGoneIsListed(t *testing.T) {
	p, store := withOneMachine(t)
	var machine queue.StoredMachine
	if err := json.Unmarshal(store.stored, &machine); err != nil {
		t.Fatal(err)
	}
	machine.Share = queue.Share{Everyone: true, People: []string{"gone", "u3"}, Groups: []string{"g1", "archived"}}
	machine.Owner.Person = "u7"
	store.stored, _ = json.Marshal(machine)
	rows, err := p.run(ownersCall(nil), "machines", nil)
	if err != nil {
		t.Fatal(err)
	}
	shares := `"shares":[{"kind":"everyone","id":"everyone","name":"Everyone"},{"kind":"person","id":"gone","name":null},{"kind":"person","id":"u3","name":"Ben Ito"},` +
		`{"kind":"group","id":"g1","name":"Studio"},{"kind":"group","id":"archived","name":null}]`
	if auth.PlacesDecide() { // where a group gives nobody anything
		note := `,"note":"` + givesNothing + `"}`
		shares = strings.NewReplacer(`"Studio"}`, `"Studio"`+note, `"archived","name":null}`, `"archived","name":null`+note).Replace(shares)
	}
	if got := string(rows[0].Payload); !strings.Contains(got, shares) || !strings.Contains(got, `"owner":null`) {
		t.Errorf("the machine is %s, want %s and no owner's name", got, shares)
	}
	p.people = &twoPeople{failed: errors.New("no answer in time")}
	if rows, err := p.run(ownersCall(nil), "machines", nil); rows != nil || !errors.Is(err, unavailable) {
		t.Errorf("with the Engine silent: %v %v", rows, err)
	}
}
