package fleet

// ticks_test.go -- Fleet where places decide: whom a member can lend to, what a group gives, and
// what goes on once a permission is gone.

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/queue"
)

// byPlace is Fleet with one machine of the member's own on an instance where places decide. Its
// people are read by the Engine, and so are everybody's rights. ticks are the member's.
func byPlace(t *testing.T, ticks ...string) (*provider, *oneMachine) {
	t.Helper()
	t.Cleanup(auth.SetPlacesDecide(true))
	p, store := withOneMachine(t)
	store.stored = bytes.ReplaceAll(store.stored, []byte(`"a1"`), []byte(`"self"`))
	holds(t, p, ticks...)
	return p, store
}

// holds makes these the ticks of the member.
func holds(t *testing.T, p *provider, ticks ...string) {
	t.Helper()
	rows := discoverytest.OnTheTeam(discoverytest.Person, auth.PlaceMember, ticks...)
	rows = append(rows, discoverytest.OnTheTeam("boss", auth.PlaceManager)...)
	rows = append(rows, discoverytest.OnTheTeam("u2", auth.PlaceMember)...)
	rows = append(rows, discoverytest.OnTheTeam("u3", auth.PlaceMember)...)
	rows = append(rows, discoverytest.OnTheTeam("u4", auth.PlaceMember)...)
	rows = append(rows, discoverytest.OnTheTeam("u5", auth.PlaceMember)...)
	rows = append(rows, discoverytest.OnTheTeam("u6", auth.PlaceMember)...)
	// The name of u5 is the beginning of their address, and that of u6 is an address.
	names := map[string]string{"boss": "Mia Lang", "u2": "Cleo Park", "u3": "Ben Ito", "u4": "Ben Ito", "u5": "u5", "u6": "dana@example.test"}
	for _, row := range rows {
		if name := names[row.ID]; name != "" && row.Kind == "v1:identity:user" {
			row.Fields["displayName"] = name
		}
	}
	rows = append(rows,
		discoverytest.Row{Kind: "v1:identity:group", ID: "g1", Fields: map[string]any{"name": "Studio", "kind": "custom", "accountId": "self", "status": "active"}},
		discoverytest.Row{Kind: "v1:identity:groupMembership", ID: "g1-u3", Fields: map[string]any{"groupId": "g1", "userId": "v1:identity:user:u3", "status": "active", "accountId": "self"}})
	p.engine = discoverytest.Instance(t, auth.RoleMember, false, "", rows...)
	p.people, p.resolve = engineDirectory{p.engine}, p.authority
}

// sharedNow is whom the machine is lent to since the last change.
func sharedNow(t *testing.T, store *oneMachine) queue.Share {
	t.Helper()
	var machine queue.StoredMachine
	if err := json.Unmarshal(store.changed, &machine); err != nil {
		t.Fatalf("nothing was stored: %v", err)
	}
	return machine.Share
}

func onTheTeam(id string, role auth.Role) context.Context {
	return discoverytest.CallOf("v1:identity:user:"+id, role, "self", nil)
}

var theMember = onTheTeam(discoverytest.Person, auth.RoleMember)

func TestAMemberLendsToPeopleByNameAndPlace(t *testing.T) {
	p, store := byPlace(t, "fleet/see", "fleet/add", "fleet/lend")
	const want = `{"recipients":[{"id":"person.u5","kind":"person","name":"No name given yet","detail":"Team member"},` +
		`{"id":"person.u6","kind":"person","name":"No name given yet","detail":"Team member"},` +
		`{"id":"person.u3","kind":"person","name":"Ben Ito","detail":"Team member"},{"id":"person.u4","kind":"person","name":"Ben Ito","detail":"Team member"},` +
		`{"id":"person.u2","kind":"person","name":"Cleo Park","detail":"Team member"},{"id":"person.boss","kind":"person","name":"Mia Lang","detail":"Manager"}]}`
	for who, ctx := range map[string]context.Context{"a member": theMember, "their agent provider": discoverytest.AssistantIn(auth.RoleMember, "self")} {
		if rows, err := p.run(ctx, "recipients", nil); err != nil || string(rows[0].Payload) != want {
			t.Errorf("%s is told %v %v, want\n%s", who, rows, err, want)
		}
	}
	to := func(kind, who string) map[string]any {
		return map[string]any{"id": "m1", "capability": "inference", "kind": kind, "who": who}
	}
	for who, c := range map[string]struct{ says, about string }{
		"boss": {`Let "Mia Lang" use inference on "studio".`, "This is a Manager. People choose their own names."},
		"u3":   {`Let "Ben Ito" use inference on "studio".`, "This is a team member. Somebody else has the same name, and this may not be the one you mean."},
		"u5":   {`Let somebody who has given no name yet use inference on "studio".`, "This is a team member. Somebody else has given no name either, and this may not be the one you mean."},
	} {
		var w words
		payload(t, p, theMember, "lendSays", to("person", who), &w)
		if w.Says != c.says || len(w.Details) != 3 || w.Details[1] != c.about {
			t.Errorf("%s: %q", who, w)
		}
		fits(t, w)
	}
	if _, err := p.run(theMember, "lend", to("person", "boss")); err != nil || !slices.Equal(sharedNow(t, store).People, []string{"u2", "boss"}) {
		t.Errorf("lending to somebody: %v", err)
	}
	if _, err := p.run(theMember, "lend", to("person", "nobody")); !errors.Is(err, memql.ErrInvalidArgument) {
		t.Errorf("lending to nobody: %v", err)
	}
	// What could not be read is said to be that, and nobody is left out in silence.
	discoverytest.NeverRefused(t, "the recipients", theMember, func(ctx context.Context) error {
		list, err := p.people.roster(ctx, "self")
		if err == nil && len(list) != 7 {
			return memql.ErrCapabilityNotHeld
		}
		return err
	})
}

// Whoever manages people sees the addresses, as before.
func TestTheManagerLendsToPeopleByTheirAddress(t *testing.T) {
	p, store := byPlace(t)
	store.stored = bytes.ReplaceAll(store.stored, []byte(`"u1"`), []byte(`"boss"`))
	rows, err := p.run(onTheTeam("boss", auth.RoleManager), "recipients", nil)
	if err != nil || !strings.Contains(string(rows[0].Payload), `"name":"Ben Ito","detail":"u3@example.test"`) || strings.Contains(string(rows[0].Payload), "group") {
		t.Errorf("a Manager is told %v %v", rows, err)
	}
}

func TestAGroupIsLentNothingByPlace(t *testing.T) {
	p, store := byPlace(t, "fleet/see", "fleet/add", "fleet/lend")
	var machine queue.StoredMachine
	if err := json.Unmarshal(store.stored, &machine); err != nil {
		t.Fatal(err)
	}
	machine.Share = queue.Share{Groups: []string{"g1"}}
	store.stored, _ = json.Marshal(machine)
	sees := func(who string) string {
		t.Helper()
		rows, err := p.run(onTheTeam(who, auth.RoleMember), "machines", nil)
		if err != nil {
			return err.Error()
		}
		return string(rows[0].Payload)
	}
	holds(t, p, "fleet/see", "fleet/add", "fleet/lend")
	if access, err := p.authority(t.Context(), queue.Actor{Account: "self", Person: "u3"}); err != nil || len(access.Groups) != 0 {
		t.Errorf("a group gives %v, %v", access.Groups, err)
	}
	// The owner of the machine sees that it is shared, and that this gives nothing.
	const kept = `"shares":[{"kind":"group","id":"g1","name":null,"note":"It gives nobody the machine, and can be taken back."}]`
	if got := sees(discoverytest.Person); !strings.Contains(got, kept) {
		t.Errorf("the owner of the machine sees %s", got)
	}
	group := map[string]any{"id": "m1", "capability": "inference", "kind": "group", "who": "g1"}
	for method, args := range map[string]map[string]any{"lend": group, "lendSays": group, "share": {"id": "m1", "share": map[string]any{"groups": []any{"g1"}}}} {
		store.changed = nil
		if _, err := p.run(theMember, method, args); !errors.Is(err, memql.ErrInvalidArgument) || store.changed != nil {
			t.Errorf("%s with a group: %v", method, err)
		}
	}
	// What a group was lent before can still be taken back.
	if _, err := p.run(theMember, "unlend", group); err != nil || len(sharedNow(t, store).Groups) != 0 {
		t.Errorf("taking it back: %v", err)
	}
	for what, share := range map[string]any{"everybody": map[string]any{"everyone": true}, "people": map[string]any{"people": []any{"u3"}}} {
		if _, err := p.run(theMember, "share", map[string]any{"id": "m1", "share": share}); err != nil {
			t.Errorf("lending to %s: %v", what, err)
		}
	}
	// Nor is a group offered.
	if err := p.engine.RegisterIntegration(p); err != nil {
		t.Fatal(err)
	}
	store.reads = map[string]any{"SELECT payload FROM fleet_machine": []driver.Value{store.stored}}
	for _, record := range []string{"", "m1"} {
		args := map[string]any{"app": "fleet"}
		if record != "" {
			args["recordType"], args["recordId"] = "machine", record
		}
		offers, err := discovery.Read(theMember, p.engine, "appForMe", args)
		if err != nil {
			t.Fatal(err)
		}
		said, _ := json.Marshal(offers)
		if record != "" && !strings.Contains(string(said), "Let one person of fleetRecipients") {
			t.Errorf("the catalogue does not offer lending: %s", said)
		}
		if record != "" && !strings.Contains(string(said), "Stop sharing at once with one person, one group or everyone.\"") {
			t.Errorf("the catalogue does not offer to take a share back: %s", said)
		}
		if text := string(said); strings.Contains(text, "one person or group of") || strings.Contains(text, "people and groups") || !strings.Contains(text, "fleetRecipients") {
			t.Errorf("the catalogue offers a group: %s", text)
		}
	}
}

// What an assistant is told of the list goes by the same rule.
func TestTheWordsForWhomItCanBeLentToGoByPlace(t *testing.T) {
	discoverytest.RolesDecide(t)
	says := func() map[string]string {
		for _, m := range discovery.Marks() {
			if m.Operation == "fleetRecipients" {
				told := map[string]string{}
				for _, field := range m.Offered.Read.Fields {
					told[field.Name] = field.Says
				}
				return told
			}
		}
		return nil
	}
	if got := says(); got["detail"] != "A person's email address, or how many are in the group." || !strings.HasPrefix(got["kind"], "person or group;") {
		t.Errorf("without places: %v", got)
	}
	t.Cleanup(auth.SetPlacesDecide(true))
	if got := says(); got["detail"] != "A person's email address, or their place on the team." || !strings.HasPrefix(got["kind"], "person;") {
		t.Errorf("with places: %v", got)
	}
}

// The names on the list of machines are those that everybody on the team is told.
func TestAMemberSeesWhoseMachineItIs(t *testing.T) {
	p, store := byPlace(t, "fleet/see", "fleet/add", "fleet/lend")
	store.second, store.lent = "attic", "boss"
	var machine queue.StoredMachine
	if err := json.Unmarshal(store.stored, &machine); err != nil {
		t.Fatal(err)
	}
	machine.Share.People = []string{"u2", "u5", "u6"}
	store.stored, _ = json.Marshal(machine)
	sees := func(ctx context.Context) (owners map[string]string, shared []string) {
		t.Helper()
		var list struct {
			Machines []struct {
				Name, Owner  string
				Capabilities []struct{ Shares []struct{ ID, Name string } }
			}
		}
		payload(t, p, ctx, "machines", nil, &list)
		owners = map[string]string{}
		for _, m := range list.Machines {
			owners[m.Name] = m.Owner
			for _, c := range m.Capabilities {
				for _, share := range c.Shares {
					shared = append(shared, share.ID+" "+share.Name)
				}
			}
		}
		return owners, shared
	}
	// An address is no name, and neither is the beginning of one.
	for who, ctx := range map[string]context.Context{"a member": theMember, "their agent provider": discoverytest.AssistantIn(auth.RoleMember, "self")} {
		owners, shared := sees(ctx)
		if !reflect.DeepEqual(owners, map[string]string{"studio": discovery.NoName, "attic": "Mia Lang"}) ||
			!slices.Equal(shared, []string{"u2 Cleo Park", "u5 " + discovery.NoName, "u6 " + discovery.NoName}) {
			t.Errorf("%s is told that the owners are %v, and that it is shared with %v", who, owners, shared)
		}
	}
	// What could not be read is said to be that.
	discoverytest.NeverRefused(t, "the names", theMember, func(ctx context.Context) error {
		name, err := p.naming(ctx)(queue.Person, "u6")
		if err == nil && name != discovery.NoName {
			return memql.ErrCapabilityNotHeld
		}
		return err
	})
	// Whoever may see the addresses is told the names as they are.
	name, err := p.naming(onTheTeam("boss", auth.RoleManager))(queue.Person, "u6")
	if err != nil || name != "dana@example.test" {
		t.Errorf("a Manager is told %q, %v", name, err)
	}
}

// What was let through finishes, and ends with the permission: nothing starts by it afterwards.
func TestNothingOfFleetStartsOnceThePermissionIsGone(t *testing.T) {
	all := []string{"fleet/see", "fleet/use", "fleet/add", "fleet/lend"}
	p, store := byPlace(t, all...)
	var machine queue.StoredMachine
	if err := json.Unmarshal(store.stored, &machine); err != nil {
		t.Fatal(err)
	}
	toBoss := map[string]any{"id": "m1", "capability": "inference", "kind": "person", "who": "boss"}
	everyone := map[string]any{"id": "m1", "share": map[string]any{"everyone": true}}
	lasts := map[string]struct {
		args  map[string]any
		takes string
	}{"pair": {nil, "fleet/add"}, "expect": {nil, "fleet/add"}, "lend": {toBoss, "fleet/lend"}, "share": {everyone, "fleet/lend"}}
	for method, c := range lasts {
		holds(t, p, all...)
		if _, err := p.run(theMember, method, c.args); err != nil {
			t.Errorf("%s with the permission: %v", method, err)
		}
		// Another permission of Fleet's does not do.
		holds(t, p, slices.DeleteFunc(slices.Clone(all), func(tick string) bool { return tick == c.takes })...)
		store.changed = nil
		if _, err := p.run(theMember, method, c.args); !errors.Is(err, memql.ErrCapabilityNotHeld) || store.changed != nil {
			t.Errorf("%s without %s: %v", method, c.takes, err)
		}
	}
	// A code that was given before adds no machine afterwards.
	store.reads = map[string]any{"INSERT INTO fleet_throttle": []driver.Value{int64(1)}, readInvite: []driver.Value{"self"},
		"SELECT digest,person FROM fleet_invite": []driver.Value{digest(pairingCode), "u1"}}
	for _, c := range []struct {
		ticks []string
		adds  bool
	}{{all, true}, {[]string{"fleet/see", "fleet/use", "fleet/lend"}, false}} {
		holds(t, p, c.ticks...)
		store.device = ""
		if _, err := p.pair(t.Context(), "192.0.2.1", pairing{Code: pairingCode, Name: "attic", hardware: hardware{Chip: "Example M1", Memory: 64, Version: "1"}}); (err == nil) != c.adds || (store.device != "") != c.adds {
			t.Errorf("a code with %v: %v, and %q is stored", c.ticks, err, store.device)
		}
	}
	store.reads = nil
	// A loan gives work to the machine for as long as its owner may lend.
	machine.Share = queue.Share{People: []string{"boss"}}
	store.stored, _ = json.Marshal(machine)
	usable := func() bool {
		t.Helper()
		var is bool
		if err := p.with(t.Context(), "self", func(s *session) error {
			m, _ := s.machine(queue.Actor{Account: "self", Person: "boss"}, machine.Agent)
			is = m.Usable
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return is
	}
	holds(t, p, all...)
	if !usable() {
		t.Error("what is lent cannot be used")
	}
	holds(t, p, "fleet/see", "fleet/use", "fleet/add")
	if usable() {
		t.Error("what was lent is still used after the permission to lend is gone")
	}
}
