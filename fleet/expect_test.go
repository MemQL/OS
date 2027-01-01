package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/queue"
)

// status is what fleetExpected answers u1 in self.
func status(t *testing.T, p *provider) map[string]any {
	t.Helper()
	rows, err := p.run(through(ownersCall(map[string]any{"class": "assistant"}), theOwner), "expected", nil)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	var row map[string]any
	if err := json.Unmarshal(rows[0].Payload, &row); err != nil {
		t.Fatal(err)
	}
	return row
}

func TestAPressIsOpenForHalfAnHour(t *testing.T) {
	p, _, _ := withAYard(t)
	needs := []any{"Apple Silicon", "macOS 14 or later", "16 GB of memory"}
	if got := status(t, p); !reflect.DeepEqual(got, map[string]any{"open": false, "until": nil, "name": nil, "systems": []any{}, "command": nil, "why": noCockpit, "needs": needs}) {
		t.Error("before a press:", got)
	}
	// An assistant presses for its person, as the page does.
	if rows, err := p.run(through(ownersCall(map[string]any{"class": "assistant"}), theOwner), "expect", nil); err != nil || string(rows[0].Payload) != `{"ok":true}` {
		t.Fatal(rows, err)
	}
	until := readAt.Add(30 * time.Minute)
	if got := status(t, p); got["open"] != true || got["until"] != until.Format(time.RFC3339) {
		t.Error("after a press:", got)
	}
	// Another press starts the half hour again.
	p.now = func() time.Time { return readAt.Add(10 * time.Minute) }
	press(t, p, "u1", "self")
	if got := status(t, p); got["until"] != until.Add(10*time.Minute).Format(time.RFC3339) {
		t.Error("after another press:", got)
	}
	p.now = func() time.Time { return readAt.Add(40 * time.Minute) }
	if got := status(t, p); got["open"] != false || got["until"] != nil {
		t.Error("after half an hour:", got)
	}
}

// A press counts where it was made. In another of the person's accounts nothing
// is open.
func TestAPressIsShownWhereItWasMade(t *testing.T) {
	discoverytest.BothWays(t, testAPressIsShownWhereItWasMade)
}

func testAPressIsShownWhereItWasMade(t *testing.T) {
	p, _, _ := withAYard(t)
	if !auth.PlacesDecide() { // there is one organization there
		press(t, p, "u1", "a2")
	}
	if got := status(t, p); got["open"] != false || got["until"] != nil {
		t.Error("a press in another account shows here:", got)
	}
	press(t, p, "u2", "self")
	if got := status(t, p); got["open"] != false {
		t.Error("another person's press shows here:", got)
	}
}

// The name is shown while the press is open, so that a page that is loaded anew
// has it, and goes with it. Another press brings its own, or none.
func TestTheNameGoesWithThePress(t *testing.T) {
	discoverytest.BothWays(t, testTheNameGoesWithThePress)
}

func testTheNameGoesWithThePress(t *testing.T) {
	p, y, _ := withAYard(t)
	pressNamed(t, p, "u1", "self", "Front desk")
	if got := status(t, p); got["name"] != "Front desk" {
		t.Error("after the press:", got)
	}
	pressNamed(t, p, "u1", "self", "Back office")
	if got := status(t, p); got["name"] != "Back office" {
		t.Error("after another press:", got)
	}
	press(t, p, "u1", "self")
	if got := status(t, p); got["open"] != true || got["name"] != nil {
		t.Error("after a press without a name:", got)
	}
	if !auth.PlacesDecide() {
		pressNamed(t, p, "u1", "a2", "Elsewhere")
	}
	if got := status(t, p); got["name"] != nil {
		t.Error("the name of a press in another account shows here:", got)
	}
	pressNamed(t, p, "u1", "self", "Front desk")
	p.now = func() time.Time { return readAt.Add(30 * time.Minute) }
	if got := status(t, p); got["open"] != false || got["name"] != nil {
		t.Error("after half an hour:", got)
	}
	if err := p.maintain(t.Context()); err != nil || len(y.kept.windows) != 0 {
		t.Error("the name was kept", err, y.kept.windows)
	}
}

// The name is held to the rules of a renamed machine. A press with a name that
// is refused is none.
func TestANameThatAMachineCannotHave(t *testing.T) {
	p, y, _ := withAYard(t)
	for _, name := range []any{" ", "Front\ndesk", "Front\x00desk", "\xff", strings.Repeat("a", 121), strings.Repeat("é", 61), 7, []any{"Front desk"}} {
		if rows, err := p.run(ownersCall(nil), "expect", map[string]any{"name": name}); rows != nil || !errors.Is(err, memql.ErrInvalidArgument) {
			t.Errorf("%q: %v %v", name, rows, err)
		}
		if text, ok := name.(string); ok && queue.ValidName(text) {
			t.Errorf("a machine can be renamed to %q", name)
		}
	}
	if len(y.kept.windows) != 0 {
		t.Error("a press was kept", y.kept.windows)
	}
	for _, name := range []any{nil, "", "Jo's “desk”", strings.Repeat("a", 120)} {
		if _, err := p.run(ownersCall(nil), "expect", map[string]any{"name": name}); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	// The right comes first: whoever may not have machines hears that alone.
	if _, err := p.run(callOf("v1:identity:user:u3", nil), "expect", map[string]any{"name": " "}); !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Error(err)
	}
}

// Either there is a command, or a sentence says why there is none.
func TestTheCommandOrWhyThereIsNone(t *testing.T) {
	for what, c := range map[string]struct {
		change       func(*provider)
		command, why any
	}{
		"all is there":                 {func(*provider) {}, theCommand, nil},
		"no Cockpit is handed out":     {func(p *provider) { p.noProgram = func(context.Context) bool { return true } }, nil, noCockpit},
		"nothing is encrypted":         {func(p *provider) { p.commands = nil }, nil, noHTTPS},
		"this node knows no page":      {func(p *provider) { p.approvals = nil }, nil, notSwitchedOn},
		"the sign-in node has no page": {func(p *provider) { p.noPage = func(context.Context) bool { return true } }, nil, notSwitchedOn},
	} {
		p, _, _ := withAYard(t)
		handsOut(p)
		c.change(p)
		if got := status(t, p); got["command"] != c.command || got["why"] != c.why {
			t.Errorf("%s: %v", what, got)
		}
	}
	for _, why := range []string{noCockpit, noHTTPS, notSwitchedOn} {
		if !strings.HasSuffix(why, ".") || strings.ContainsAny(why, "'\\\n") {
			t.Errorf("%q is not a sentence for a page and a script", why)
		}
	}
}

func TestTheCommandNamesTheInterface(t *testing.T) {
	another := map[string]string{}
	for system, command := range theCommands {
		another[system] = strings.ReplaceAll(command, "os.example.test", "os.example.test:8443")
	}
	for address, want := range map[string]map[string]string{
		"https://os.example.test/":      theCommands,
		"https://os.example.test:8443/": another,
		"http://os.example.test/":       nil,
		"":                              nil,
	} {
		home, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if got := cockpitCommand(home); !maps.Equal(got, want) {
			t.Errorf("%s: %q", address, got)
		}
	}
}

// Each system has its own command, and what a machine of it needs. A page that is
// older than that goes by the one for a Mac.
func TestEachSystemHasItsCommand(t *testing.T) {
	p, _, _ := withAYard(t)
	handsOut(p)
	got := status(t, p)
	list, _ := got["systems"].([]any)
	var order []string
	for _, row := range list {
		at := row.(map[string]any)
		id, _ := at["id"].(string)
		order = append(order, id)
		if at["command"] != theCommands[id] || at["name"] == "" || at["in"] == "" || len(at["inference"].([]any)) == 0 || len(at["workbench"].([]any)) == 0 {
			t.Errorf("%s: %v", id, at)
		}
		away, _ := at["remove"].(string)
		if at["status"] == "" || !strings.HasSuffix(away, " remove") || at["removeProgram"] != away+" --keep-data" || !strings.Contains(away, "https://") {
			t.Errorf("%s is removed with %v", id, at)
		}
	}
	if !slices.Equal(order, contract.Systems) || got["command"] != theCommand {
		t.Errorf("the systems are %v, and the command is %v", order, got["command"])
	}
	// What a machine needs is what its program asks of it.
	for _, m := range contract.Models[:1] {
		if want := fmt.Sprintf("%d GB of memory", m.Memory); !slices.Contains(systems[0].Inference, want) {
			t.Errorf("the smallest model needs %s, and a person reads %v", want, systems[0].Inference)
		}
		if want := fmt.Sprintf("with %d GB of its own memory", m.Card); !strings.HasSuffix(aCard, want) {
			t.Errorf("the smallest model needs a card %s, and a person reads %q", want, aCard)
		}
	}
	p.commands = nil
	if got := status(t, p); len(got["systems"].([]any)) != 0 {
		t.Error("without a command there is", got["systems"])
	}
}

func TestNobodyPressesWithoutTheRight(t *testing.T) {
	p, y, _ := withAYard(t)
	for _, method := range []string{"expect", "expected"} {
		if rows, err := p.run(callOf("v1:identity:user:u3", nil), method, nil); rows != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Error(method, rows, err)
		}
		if _, err := p.run(ownersCall(nil), method, map[string]any{"account": "a2"}); !errors.Is(err, memql.ErrInvalidArgument) {
			t.Error(method, "took an account from outside", err)
		}
	}
	if len(y.kept.windows) != 0 {
		t.Error("a press was kept", y.kept.windows)
	}
}

// Fleet offers the press and how it stands, in words, and what it answers has
// each value that it names.
func TestFleetOffersToAddAMachine(t *testing.T) {
	marks := map[string]discovery.Mark{}
	for _, m := range discovery.Marks() {
		if m.App == "fleet" {
			marks[m.Operation+"."+m.Intent] = m
		}
	}
	add, stands := marks["fleetExpect.add"], marks["fleetExpected.status"]
	if add.Offered.Action == nil || add.Offered.Action.Touch != "" || add.RequiresRecord || !maps.Equal(add.Inputs, map[string]string{"name": discovery.Person}) || !slices.Equal(add.Affects, []string{"fleetExpected"}) {
		t.Errorf("the press: %+v", add)
	}
	if stands.Offered.Read == nil || stands.Offered.Read.Rows != "" {
		t.Fatalf("how it stands: %+v", stands)
	}
	p, _, _ := withAYard(t)
	answer := status(t, p)
	for _, field := range stands.Offered.Read.Fields {
		if _, ok := answer[field.Name]; !ok {
			t.Error("nothing is answered under", field.Name)
		}
		delete(answer, field.Name)
	}
	if len(answer) != 0 {
		t.Error("kept back:", slices.Collect(maps.Keys(answer)))
	}
}

// The door's tests read this answer from a file, as they do the machines.
func TestTheFileTheDoorsTestsReadIsHowItStands(t *testing.T) {
	p, _, _ := withAYard(t)
	handsOut(p)
	pressNamed(t, p, "u1", "self", "Front desk")
	file, err := os.ReadFile("testdata/assistant/fleetExpected.json")
	var kept map[string]any
	if err != nil || json.Unmarshal(file, &kept) != nil {
		t.Fatal("no file", err)
	}
	if got := status(t, p); !reflect.DeepEqual(kept, got) {
		t.Errorf("the file has %v, and Fleet answers %v", kept, got)
	}
}

// Old presses are swept, as codes are.
func TestExpiredPressesAreSwept(t *testing.T) {
	p, y, _ := withAYard(t)
	press(t, p, "u1", "self")
	if err := p.maintain(t.Context()); err != nil || len(y.kept.windows) != 1 {
		t.Fatal("a press that is still open", err, y.kept.windows)
	}
	p.now = func() time.Time { return readAt.Add(30 * time.Minute) }
	if err := p.maintain(t.Context()); err != nil || len(y.kept.windows) != 0 {
		t.Error("a press that is over", err, y.kept.windows)
	}
}
