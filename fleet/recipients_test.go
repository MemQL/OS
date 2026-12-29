package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/queue"
)

// twoPeople is what the test account's managers are told: its people and its
// groups. It answers nobody else.
type twoPeople struct {
	asked  int
	hidden bool  // the caller may not see who is in the account
	failed error // the Engine did not answer
}

func (d *twoPeople) roster(_ context.Context, account string) ([]recipient, error) {
	d.asked++
	if d.failed != nil {
		return nil, d.failed
	}
	if d.hidden || account != "self" {
		return nil, nil
	}
	return []recipient{
		{Kind: queue.Person, who: "u1", Name: "Ana Diaz", Detail: "ana@example.test"},
		{Kind: queue.Person, who: "u3", Name: "Ben Ito", Detail: "ben@example.test"},
		{Kind: queue.Group, who: "g1", Name: "Studio", Detail: "2 people"},
		{Kind: queue.Person, who: "not an/id", Name: "Eve", Detail: "eve@example.test"},
	}, nil
}

func (d *twoPeople) name(_ context.Context, kind queue.Kind, id string) (string, error) {
	return map[string]string{"person u1": "Ana Diaz", "person u2": "Cleo Park", "person u3": "Ben Ito", "group g1": "Studio"}[string(kind)+" "+id], d.failed
}

// Whom a machine can be lent to are the account's people and groups, as the
// Engine shows them to whoever asks. The person themselves is not among them.
func TestTheRecipientsAreTheAccountsOwn(t *testing.T) {
	discoverytest.BothWays(t, testTheRecipientsAreTheAccountsOwn)
}

func testTheRecipientsAreTheAccountsOwn(t *testing.T) {
	p, _ := withOneMachine(t)
	people := p.people.(*twoPeople)
	list := func(ctx context.Context) (string, error) {
		rows, err := p.run(ctx, "recipients", nil)
		if err != nil {
			return "", err
		}
		return string(rows[0].Payload), nil
	}
	const want = `{"recipients":[{"id":"person.u3","kind":"person","name":"Ben Ito","detail":"ben@example.test"},{"id":"group.g1","kind":"group","name":"Studio","detail":"2 people"}]}`
	if got, err := list(ownersCall(nil)); got != want || err != nil {
		t.Errorf("the owner is told %s, %v; want %s", got, err, want)
	}
	people.hidden = true
	if got, err := list(ownersCall(nil)); got != `{"recipients":[]}` || err != nil {
		t.Errorf("somebody who may not see the people is told %s, %v", got, err)
	}
	people.hidden, people.failed = false, errors.New("no answer in time")
	if got, err := list(ownersCall(nil)); !errors.Is(err, unavailable) || !discoverytest.TriesAgain(err) {
		t.Errorf("with the Engine silent: %s, %v", got, err)
	}
	// Whoever may not lend is told nothing, and the Engine is not even asked.
	people.failed, people.asked = nil, 0
	p.resolve = func(context.Context, queue.Actor) (queue.Access, error) { return queue.Access{Role: "admin"}, nil }
	if got, err := list(ownersCall(nil)); !errors.Is(err, memql.ErrCapabilityNotHeld) || people.asked != 0 {
		t.Errorf("without the right to lend: %s, %v, with %d questions", got, err, people.asked)
	}
}

// The real Engine answers a manager with the people and groups of the account
// they are in, as it does on its own page, and nobody else.
func TestTheEngineSaysWhoIsInTheAccount(t *testing.T) {
	discoverytest.RolesDecide(t)
	user := func(id, name, role string, active bool) discoverytest.Row {
		return discoverytest.Row{Kind: "v1:identity:user", ID: id, Fields: map[string]any{"role": role, "active": active, "displayName": name, "primaryEmail": id + "@example.test"}}
	}
	group := func(id, name, account, status string) discoverytest.Row {
		return discoverytest.Row{Kind: "v1:identity:group", ID: id, Fields: map[string]any{"name": name, "kind": "custom", "accountId": account, "status": status}}
	}
	member := func(group, person, status string) discoverytest.Row {
		return discoverytest.Row{Kind: "v1:identity:groupMembership", ID: group + "-" + person, Fields: map[string]any{"groupId": group, "userId": "v1:identity:user:" + person, "status": status, "accountId": "self"}}
	}
	rows := []discoverytest.Row{
		{Kind: "v1:accounts:account", ID: "self", Fields: map[string]any{"name": "Company", "status": "active", "ownerUserId": "v1:identity:user:u9"}},
		user("u2", "Ben Ito", "user", true), user("u3", "", "viewer", true), user("u4", "Gone Away", "user", false),
		group("g1", "Studio", "self", "active"), group("g2", "Old", "self", "archived"), group("g3", "Theirs", "c9", "active"),
		member("acct-self", "u2", "active"), member("acct-self", "u3", "active"), member("g1", "u2", "active"), member("g1", "u4", "active"), member("g1", "u3", "removed"),
	}
	for role, sees := range map[auth.Role]bool{auth.RoleOwner: true, auth.RoleDeveloper: true, auth.RoleAdmin: true, auth.RoleWriter: false, discoverytest.Viewer: false} {
		d := engineDirectory{discoverytest.Instance(t, role, false, `{"Revision":"r1"}`, rows...)}
		for whose, ctx := range map[string]context.Context{"a person": discoverytest.CallIn(role, "self", nil), "an assistant": discoverytest.AssistantIn(role, "self")} {
			list, err := d.roster(ctx, "self")
			if err != nil {
				t.Fatalf("%s as %s: %v", whose, role, err)
			}
			var told []string
			for _, r := range list {
				told = append(told, string(r.Kind)+" "+r.who+" "+r.Name+" "+r.Detail)
			}
			slices.Sort(told)
			var want []string
			if sees {
				want = []string{"group g1 Studio 1 person", "person u1 A Person person@example.test", "person u2 Ben Ito u2@example.test", "person u3 u3@example.test u3@example.test"}
			}
			// The account's own group is there too, by whatever name it has.
			told = slices.DeleteFunc(told, func(s string) bool { return strings.HasPrefix(s, "group acct-self ") })
			if !reflect.DeepEqual(told, want) {
				t.Errorf("%s as %s is told\n%q\nwant\n%q", whose, role, told, want)
			}
		}
	}
}

// A name is what the Engine tells the caller. Somebody who is gone has none, and
// neither has a group that the caller may not see. That is no failure.
func TestTheEngineNamesOnlyWhoIsThere(t *testing.T) {
	discoverytest.BothWays(t, testTheEngineNamesOnlyWhoIsThere)
}

func testTheEngineNamesOnlyWhoIsThere(t *testing.T) {
	rows := []discoverytest.Row{
		{Kind: "v1:identity:user", ID: "u2", Fields: map[string]any{"role": "user", "active": true, "displayName": "Ben Ito"}},
		{Kind: "v1:identity:user", ID: "u4", Fields: map[string]any{"role": "user", "active": false, "displayName": "Gone Away"}},
		{Kind: "v1:identity:group", ID: "g1", Fields: map[string]any{"name": "Studio", "kind": "custom", "accountId": "self", "status": "active"}},
		{Kind: "v1:identity:group", ID: "g2", Fields: map[string]any{"name": "Old", "kind": "custom", "accountId": "self", "status": "archived"}},
	}
	d := engineDirectory{discoverytest.Instance(t, auth.RoleOwner, false, `{"Revision":"r1"}`, rows...)}
	ctx := discoverytest.AssistantIn(auth.RoleOwner, "self")
	for _, c := range []struct {
		kind     queue.Kind
		id, want string
	}{{queue.Person, "u2", "Ben Ito"}, {queue.Person, "u4", ""}, {queue.Person, "u9", ""}, {queue.Group, "g1", "Studio"}, {queue.Group, "g2", ""}, {queue.Group, "g9", ""}, {queue.Person, `u2" || true || "`, ""}, {queue.Everyone, "everyone", ""}} {
		if got, err := d.name(ctx, c.kind, c.id); got != c.want || err != nil {
			t.Errorf("%s %s is called %q, %v; want %q", c.kind, c.id, got, err, c.want)
		}
	}
	for what, ask := range map[string]func(context.Context) error{
		"the name of a person": func(ctx context.Context) error {
			got, err := d.name(ctx, queue.Person, "u2")
			if err == nil && got != "Ben Ito" {
				return memql.ErrCapabilityNotHeld
			}
			return err
		},
		"the name of a group": func(ctx context.Context) error {
			got, err := d.name(ctx, queue.Group, "g1")
			if err == nil && got != "Studio" {
				return memql.ErrCapabilityNotHeld
			}
			return err
		},
		"the roster": func(ctx context.Context) error {
			got, err := d.roster(ctx, "self")
			if err == nil && len(got) == 0 {
				return memql.ErrCapabilityNotHeld
			}
			return err
		},
	} {
		discoverytest.NeverRefused(t, what, ctx, func(ctx context.Context) error {
			err := ask(ctx)
			if err != nil && !errors.Is(err, unread) {
				t.Errorf("%s: it is not said that it could not be read: %v", what, err)
			}
			return err
		})
	}
}

// The Engine marks somebody who came in by the link of an invitation, as long as nobody
// has shown that the address is theirs. Where the mark is missing nothing is known. It is
// for whoever approves, and no list has it.
func TestTheEngineSaysWhoseAddressNobodyHasShown(t *testing.T) {
	var answer map[string]any
	if err := json.Unmarshal([]byte(`{"people":[{"id":"u3","name":"Ben Ito","email":"ben@example.test","addressNotShown":true},{"id":"u4","name":"Cleo Park","email":"cleo@example.test"}],
		"candidates":[{"id":"u5","name":"Eve","email":"eve@example.test","addressNotShown":true}],"groups":[{"id":"g1","name":"Studio","userIds":["u3","u4"]}]}`), &answer); err != nil {
		t.Fatal(err)
	}
	want := []recipient{
		{Kind: queue.Person, who: "u3", Name: "Ben Ito", Detail: "ben@example.test", notShown: true},
		{Kind: queue.Person, who: "u4", Name: "Cleo Park", Detail: "cleo@example.test"},
		{Kind: queue.Group, who: "g1", Name: "Studio", Detail: "2 people"},
	}
	got := recipientsIn(answer)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("in the account are %+v", got)
	}
	if list, err := json.Marshal(got); err != nil || strings.Contains(strings.ToLower(string(list)), "notshown") {
		t.Errorf("the list says it too: %s, %v", list, err)
	}
}

func payload(t *testing.T, p *provider, ctx context.Context, method string, args map[string]any, into any) {
	t.Helper()
	rows, err := p.run(ctx, method, args)
	if err != nil || len(rows) != 1 {
		t.Fatalf("%s: %v %v", method, rows, err)
	}
	if err := json.Unmarshal(rows[0].Payload, into); err != nil {
		t.Fatalf("%s: %s: %v", method, rows[0].Payload, err)
	}
}
