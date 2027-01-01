package fleet

import (
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/Engine/core/publicerror"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/discovery/offeredtest"
	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/queue"
)

// asks has the machine ask for work once, with this said of what it can be used for,
// and returns the status.
func asks(p *provider, can string) int {
	body := `{"version":"1","state":"ready","models":[],"can":` + can + `}`
	r := httptest.NewRequest("POST", "https://os.test/fleet/v1/work", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+machinesKey)
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w.Code
}

// row is the machine as its owner reads it.
func row(t *testing.T, p *provider) map[string]any {
	t.Helper()
	var answer map[string][]map[string]any
	payload(t, p, ownersCall(nil), "machines", nil, &answer)
	if len(answer["machines"]) != 1 {
		t.Fatal(answer)
	}
	return answer["machines"][0]
}

// aReference is one that the instance made earlier, as a machine sends it back.
const aReference = "ERR-0123456789abcdef0123456789abcdef"

// What a machine says of itself stands in the list, in one word and in sentences for
// a person. This queue only assigns inference, even to a machine with a workbench.
func TestWhatAMachineCanBeUsedFor(t *testing.T) {
	discoverytest.BothWays(t, testWhatAMachineCanBeUsedFor)
}

func testWhatAMachineCanBeUsedFor(t *testing.T) {
	part := func(state, why string) contract.Part { return contract.Part{State: state, Why: why} }
	ready, getting := part(contract.Ready, ""), contract.Part{State: contract.Getting, Percent: 40}
	trouble := contract.Part{State: contract.Trouble, Reference: aReference}
	noCard := part(contract.Unable, contract.WhyCard)
	said := func(state string) map[string]any { return map[string]any{"state": state} }
	offline := map[string]any{"state": "waiting", "says": "This machine is offline."}
	card := map[string]any{"state": "unable", "says": "Models need a graphics card from NVIDIA or AMD that has 8 GB of memory of its own."}
	for what, c := range map[string]struct {
		can                         contract.Ability
		state                       string
		inference, workbench        map[string]any
		theirModel, chosen, offline bool
	}{
		"it has everything, and no model is chosen": {can: contract.Ability{System: contract.Mac, Models: ready, Workbench: ready}, theirModel: true,
			state: "needs_model", inference: said("ready"), workbench: said("ready")},
		"it has everything": {can: contract.Ability{System: contract.Mac, Models: ready, Workbench: ready}, theirModel: true, chosen: true,
			state: "ready", inference: said("ready"), workbench: said("ready")},
		"other programs use its memory": {can: contract.Ability{System: contract.Mac, Models: part(contract.Ready, contract.WhyTight), Workbench: ready}, theirModel: true, chosen: true,
			state: "ready", inference: map[string]any{"state": "ready", "says": "Other programs use much of its memory right now, so its larger models wait until enough of it is free."}, workbench: said("ready")},
		"it gets its first model": {can: contract.Ability{System: contract.Mac, Models: getting, Workbench: ready},
			state: "setting_up", inference: map[string]any{"state": "getting", "percent": 40.0}, workbench: said("ready")},
		"it works, and gets ready to be a workbench": {can: contract.Ability{System: contract.Mac, Models: ready, Workbench: getting}, theirModel: true, chosen: true,
			state: "ready", inference: said("ready"), workbench: map[string]any{"state": "getting", "percent": 40.0}},
		"it is a workbench alone": {can: contract.Ability{System: contract.Windows, Models: noCard, Workbench: ready},
			state: "unable", inference: card, workbench: said("ready")},
		"it is getting ready to be a workbench alone": {can: contract.Ability{System: contract.Windows, Models: noCard, Workbench: getting},
			state: "unable", inference: card, workbench: map[string]any{"state": "getting", "percent": 40.0}},
		"it waits for its person": {can: contract.Ability{System: contract.Windows, Models: noCard, Workbench: part(contract.Waiting, contract.WhyStopped)},
			state: "unable", inference: card, workbench: map[string]any{"state": "waiting", "says": "Docker is not running. Open it, and the rest follows by itself."}},
		"it is on battery": {can: contract.Ability{System: contract.Mac, Models: part(contract.Waiting, contract.WhyPower), Workbench: ready},
			state: "waiting", inference: map[string]any{"state": "waiting", "says": "It is on battery. Plug it in, and it goes on by itself."}, workbench: said("ready")},
		"it needs the command once more": {can: contract.Ability{System: contract.Mac, Models: part(contract.Declined, ""), Workbench: part(contract.Waiting, contract.WhyMissing)},
			state: "unable", inference: said("declined"), workbench: map[string]any{"state": "waiting", "says": "There is no Docker yet that it may use. Run the command again, and it helps with that.", "command": true}},
		"it has trouble": {can: contract.Ability{System: contract.Linux, Models: trouble, Workbench: ready},
			state: "trouble", inference: map[string]any{"state": "trouble", "says": publicerror.Message, "reference": aReference}, workbench: said("ready")},
		"its person wanted no models": {can: contract.Ability{System: contract.Mac, Models: part(contract.Declined, ""), Workbench: ready},
			state: "unable", inference: said("declined"), workbench: said("ready")},
		"it can do nothing": {can: contract.Ability{System: contract.Linux, Models: part(contract.Unable, contract.WhySystemd), Workbench: part(contract.Unable, contract.WhySystemd)},
			state:     "unable",
			inference: map[string]any{"state": "unable", "says": "This Linux runs without systemd, which MemQL Cockpit needs."},
			workbench: map[string]any{"state": "unable", "says": "This Linux runs without systemd, which MemQL Cockpit needs."}},
		"it is not in touch": {can: contract.Ability{System: contract.Mac, Models: getting, Workbench: ready}, offline: true,
			state: "offline", inference: map[string]any{"state": "getting", "percent": 40.0}, workbench: offline},
		"it went offline on battery": {can: contract.Ability{System: contract.Mac, Models: part(contract.Waiting, contract.WhyPower), Workbench: ready}, offline: true,
			state: "offline", inference: offline, workbench: offline},
		"it lost contact while ready": {can: contract.Ability{System: contract.Linux, Models: ready, Workbench: ready}, theirModel: true, chosen: true, offline: true,
			state: "offline", inference: offline, workbench: offline},
		"it had no card before losing contact": {can: contract.Ability{System: contract.Windows, Models: noCard, Workbench: ready}, offline: true,
			state: "offline", inference: card, workbench: offline},
	} {
		if !c.can.Plain() {
			t.Fatal(what, "is nothing that a machine says")
		}
		p, store := withOneMachine(t)
		var machine queue.StoredMachine
		if err := json.Unmarshal(store.stored, &machine); err != nil {
			t.Fatal(err)
		}
		if !c.theirModel {
			machine.Models = []queue.Offer{}
		}
		if c.chosen {
			settings := queue.DefaultSettings()
			settings.Models[queue.Small] = []string{machine.Models[0].Name}
			values, _ := json.Marshal(map[string]queue.Settings{"self": settings})
			store.reads = map[string]any{"SELECT next_ticket,settings FROM fleet_account": []driver.Value{int64(0), values}}
		}
		store.stored, _ = json.Marshal(machine)
		if c.offline {
			store.quiet = time.Hour
		}
		can, _ := json.Marshal(c.can)
		store.can = string(can)
		got := row(t, p)
		if want := map[string]any{"inference": c.inference, "workbench": c.workbench}; got["state"] != c.state || !reflect.DeepEqual(got["uses"], want) {
			t.Errorf("%s: %v and %v, want %s and %v", what, got["state"], got["uses"], c.state, want)
		}
		offeredtest.Says(t, "fleetMachines.list", "state", c.state)
		for _, part := range []map[string]any{c.inference, c.workbench} {
			offeredtest.Says(t, "fleetMachines.list", "uses", part["state"].(string))
		}
		if c.offline {
			store.quiet = 0
			again := row(t, p)
			bench := again["uses"].(map[string]any)["workbench"].(map[string]any)
			if again["state"] == "offline" || bench["state"] != "ready" || bench["says"] != nil {
				t.Errorf("%s on reconnect: %v, %v", what, again["state"], bench)
			}
		}
	}
}

// Whoever has borrowed a machine learns whether it answers them. What else it can do,
// and how far it is, is its owner's. So nothing of that is new to them either.
func TestWhatABorrowerIsTold(t *testing.T) {
	const ready, getting, waits, trouble = `{"state":"ready"}`, `{"state":"getting","percent":40}`, `{"state":"waiting","why":"stopped"}`, `{"state":"trouble","reference":"` + aReference + `"}`
	const none, declined = `{"state":"unable","why":"card"}`, `{"state":"declined"}`
	borrower := callOf("v1:identity:user:u2", nil)
	marks := map[string]string{}
	for _, c := range []struct{ models, workbench, state string }{
		{ready, ready, "needs_model"}, {ready, getting, "needs_model"}, {getting, ready, "setting_up"}, {strings.Replace(getting, "40", "41", 1), waits, "setting_up"},
		{none, ready, "unable"}, {none, getting, "unable"}, {declined, ready, "unable"}, {declined, trouble, "unable"}, {trouble, ready, "trouble"},
	} {
		p, store := withOneMachine(t)
		p.resolve = roles(map[string]string{"u1": "owner", "u2": "user"})
		store.can = `{"system":"windows","models":` + c.models + `,"workbench":` + c.workbench + `}`
		var answer map[string][]map[string]any
		payload(t, p, borrower, "machines", nil, &answer)
		if len(answer["machines"]) != 1 || answer["machines"][0]["state"] != c.state || answer["machines"][0]["uses"] != nil {
			t.Errorf("%s: %v, want %s", store.can, answer, c.state)
		}
		mark, _, err := wait(t, p, borrower, "")
		if err != nil {
			t.Fatal(err)
		}
		if was := marks[c.state]; was != "" && was != mark {
			t.Errorf("%s is news to them", store.can)
		}
		marks[c.state] = mark
	}
	if marks["unable"] == marks["trouble"] || marks["setting_up"] == marks["needs_model"] {
		t.Error("what they see is no news to them", marks)
	}
}

// A machine whose program is older does not say what it can be used for, and neither
// does the instance. What another version said is left alone.
func TestAMachineThatDoesNotSay(t *testing.T) {
	for _, said := range []string{"", `{"system":"mac","models":{"state":"dreaming"},"workbench":{"state":"ready"}}`, `{`} {
		p, store := withOneMachine(t)
		store.can = said
		if got := row(t, p); got["uses"] != nil || got["state"] != "needs_model" {
			t.Errorf("%q: %v and %v", said, got["state"], got["uses"])
		}
	}
}

// What a machine says is kept as it is, and what is not in the words of the
// contract is refused with all of the request.
func TestWhatAMachineSaysIsKept(t *testing.T) {
	p, store := withACall(t)
	store.stored = []byte(strings.Replace(string(store.stored), `"small-model"`, `"other"`, 1))
	store.reads["SELECT payload FROM fleet_call"] = storedRows{}
	for what, can := range map[string]string{
		"a state that there is not":     `{"system":"mac","models":{"state":"dreaming"},"workbench":{"state":"ready"}}`,
		"a sentence of its own":         `{"system":"mac","models":{"state":"unable","why":"Call this number."},"workbench":{"state":"ready"}}`,
		"a name written in another way": `{"system":"mac","Models":{"state":"ready"},"workbench":{"state":"ready"}}`,
		"one inside it":                 `{"system":"mac","models":{"State":"ready"},"workbench":{"state":"ready"}}`,
		"more than there is":            `{"system":"mac","models":{"state":"ready"},"workbench":{"state":"ready"},"computer":true}`,
		"a reference that is none":      `{"system":"mac","models":{"state":"trouble","reference":"https://example.test"},"workbench":{"state":"ready"}}`,
		"another system":                `{"system":"beos","models":{"state":"ready"},"workbench":{"state":"ready"}}`,
	} {
		before := store.can
		if code := asks(p, can); code != http.StatusUnauthorized || store.can != before {
			t.Errorf("%s: %d, and it is kept: %v", what, code, store.can != before)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		began := time.Now()
		const all = `{"system":"mac","models":{"state":"ready"},"workbench":{"state":"ready"}}`
		if code := asks(p, all); code != 200 || store.can != all || time.Since(began) != 25*time.Second {
			t.Errorf("%d after %v, and %s is kept", code, time.Since(began), store.can)
		}
		// While it gets something it is not kept waiting, so that the page sees it move.
		began = time.Now()
		const some = `{"system":"mac","models":{"state":"getting","percent":7},"workbench":{"state":"ready"}}`
		if code := asks(p, some); code != 200 || store.can != some || time.Since(began) != 5*time.Second {
			t.Errorf("%d after %v, and %s is kept", code, time.Since(began), store.can)
		}
	})
}
