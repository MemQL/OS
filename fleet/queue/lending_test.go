package queue

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// shares are whom the owner's machine is lent to, as they see it.
func shares(t *testing.T, q *Queue, owner Actor, id Agent) Share {
	t.Helper()
	for _, m := range q.Machines(owner) {
		if m.Agent == id {
			return m.Share
		}
	}
	t.Fatalf("%v does not see %v", owner, id)
	return Share{}
}

// One entry is added or taken at a time. Whoever else was there stays, also
// "everyone", and a second time changes nothing.
func TestLendingLeavesTheOthers(t *testing.T) {
	q, m, _ := configured(t)
	if !q.Share(alice, m, Share{Everyone: true, People: []string{"z"}}) {
		t.Fatal("share")
	}
	for _, step := range []struct {
		does      func(*Queue, Actor, Agent, Kind, string) bool
		kind      Kind
		who       string
		everyone  bool
		people    string
		groups    string
		unchanged bool
	}{
		{(*Queue).Lend, Person, "b", true, "z b", "", false},
		{(*Queue).Lend, Group, "team", true, "z b", "team", false},
		{(*Queue).Lend, Person, "b", true, "z b", "team", true},
		{(*Queue).Lend, Group, "b", true, "z b", "team b", false},
		{(*Queue).Unlend, Person, "nobody", true, "z b", "team b", true},
		{(*Queue).Unlend, Person, "b", true, "z", "team b", false},
		{(*Queue).Unlend, Person, "b", true, "z", "team b", true},
		{(*Queue).Unlend, Everyone, "", false, "z", "team b", false},
		{(*Queue).Unlend, Everyone, "", false, "z", "team b", true},
		{(*Queue).Unlend, Group, "team", false, "z", "b", false},
	} {
		before, _ := q.Snapshot()
		if !step.does(q, alice, m, step.kind, step.who) {
			t.Fatalf("%s %s was refused", step.kind, step.who)
		}
		q = reboot(t, q)
		after, _ := q.Snapshot()
		now := shares(t, q, alice, m)
		if now.Everyone != step.everyone || strings.Join(now.People, " ") != step.people || strings.Join(now.Groups, " ") != step.groups || bytes.Equal(before, after) != step.unchanged {
			t.Errorf("after %s %q it is lent to %+v", step.kind, step.who, now)
		}
	}
}

// Only the machine's owner lends it, and only while they hold the right to.
// Taking back needs no more than the right to their own machines.
func TestOnlyTheOwnerLends(t *testing.T) {
	q, _, g := setup()
	m := machine("one")
	if !q.PairNamed(bob, m, "one") {
		t.Fatal("pair")
	}
	// alice manages the whole fleet, and it is still not hers to lend.
	for who, a := range map[string]Actor{"a manager": alice, "a viewer": guest, "somebody in another account": private, "the cluster": service, "nobody": {}} {
		if q.Lendable(a, m, Person, "c") || q.Lend(a, m, Person, "c") || q.Unlend(a, m, Person, "c") {
			t.Errorf("%s changed who may use it", who)
		}
	}
	if !q.Lendable(bob, m, Person, "c") || !q.Lend(bob, m, Person, "c") {
		t.Fatal("its owner could not lend it")
	}
	g[bob] = Access{Role: "user"}
	if q.Lendable(bob, m, Person, "a") || q.Lend(bob, m, Person, "a") {
		t.Error("lent without the right to")
	}
	if !q.Unlend(bob, m, Person, "c") {
		t.Error("could not take it back without the right to lend")
	}
	g[bob] = Access{Role: "viewer"}
	if q.Unlend(bob, m, Person, "c") {
		t.Error("changed without the right to machines")
	}
	g[bob] = Access{Role: "developer"}
	for _, c := range []struct {
		what string
		id   Agent
		kind Kind
		who  string
	}{{"nobody", m, Person, ""}, {"its owner", m, Person, bob.Person}, {"everyone", m, Everyone, "everyone"}, {"another kind", m, "company", "x"}, {"somebody, a machine that is not there", machine("two"), Person, "c"}} {
		if q.Lendable(bob, c.id, c.kind, c.who) || q.Lend(bob, c.id, c.kind, c.who) {
			t.Errorf("lent to %s", c.what)
		}
	}
	if !q.Revoke(bob, m) || q.Lendable(bob, m, Person, "c") || q.Lend(bob, m, Person, "c") || q.Unlend(bob, m, Person, "c") {
		t.Error("a machine that is gone was lent")
	}
}

// The list stays as short as the operation that replaces it whole allows.
func TestAMachineIsLentToTwoHundredAtMost(t *testing.T) {
	q, m, _ := configured(t)
	for i := range 200 {
		if !q.Lend(alice, m, []Kind{Person, Group}[i%2], "x"+strconv.Itoa(i)) {
			t.Fatal(i)
		}
	}
	if q.Lendable(alice, m, Person, "one more") || q.Lend(alice, m, Person, "one more") || !q.Lend(alice, m, Person, "x0") || !q.Unlend(alice, m, Group, "x1") || !q.Lend(alice, m, Person, "one more") {
		t.Error("the limit")
	}
}

// Whoever it is lent to can use it from then on, and no longer once it is taken
// back: the call that the machine works on for them is taken from it as well.
func TestTakingBackCountsAtOnce(t *testing.T) {
	q, m, _ := configured(t)
	req := sample()
	req.Any = true
	if q.Ask(bob, req).Refused != NoMachine {
		t.Fatal("used before it was lent")
	}
	if !q.Lend(alice, m, Person, bob.Person) || !q.Lend(alice, m, Group, "team") {
		t.Fatal("lend")
	}
	ticket := q.Ask(bob, req).Ticket
	job, ok := q.Take(m)
	if ticket == "" || !ok || job.Ticket != ticket {
		t.Fatal("not used after it was lent")
	}
	if !q.Unlend(alice, m, Person, bob.Person) || q.Alive(m, ticket, job.Attempt) || q.Ask(bob, req).Refused != NoMachine || len(q.Machines(bob)) != 0 {
		t.Error("still used after it was taken back")
	}
	if q.Ask(guest, req).Ticket == "" {
		t.Error("the group lost it too")
	}
}

// What a machine is doing, in one word. Of two that are true the first counts:
// paused, offline, needs_model, working, ready.
func TestTheStateOfAMachine(t *testing.T) {
	q, m, now := configured(t)
	is := func(when, state string, available bool) {
		t.Helper()
		if got := q.Machines(alice)[0]; got.State != state || got.Available != available {
			t.Errorf("%s it is %s, available %v; want %s, %v", when, got.State, got.Available, state, available)
		}
	}
	is("with a model", "ready", true)
	ticket := q.Ask(alice, sample()).Ticket
	job, _ := q.Take(m)
	is("at work", "working", true)
	s := q.Settings(alice.Account)
	named := s.copy()
	s.Models = map[Size][]string{}
	if !q.Configure(alice, s) {
		t.Fatal("settings")
	}
	is("at work, and its model is no longer chosen", "needs_model", false)
	if !q.Configure(alice, named) {
		t.Fatal("settings")
	}
	job, _ = q.Take(m)
	is("at work again", "working", true)
	if !q.Pause(alice, m, true) {
		t.Fatal("pause")
	}
	is("paused", "paused", false)
	if !q.Pause(alice, m, false) {
		t.Fatal("resume")
	}
	is("resumed, and not in touch yet", "offline", false)
	if !q.Offer(m, "", nil) {
		t.Fatal("offer")
	}
	is("in touch with no model", "needs_model", false)
	if !q.Offer(m, "", []Offer{{Name: "preferred:4b", Tested: true, Context: 8192}}) {
		t.Fatal("offer")
	}
	is("in touch again", "ready", true)
	*now = now.Add(3 * time.Minute)
	is("quiet for three minutes", "offline", false)
	_, _ = ticket, job
}

// Its owner and whoever manages the fleet see all of a machine. Somebody it is
// lent to sees that it is there, whose it is and what it does, and nothing of
// its models, of the others it is lent to or of when it was last in touch.
func TestWhoSeesWhatOfAMachine(t *testing.T) {
	q, _, g := setup()
	m := machine("one")
	s := DefaultSettings()
	s.Models[Small], s.Models[Large] = []string{"a:4b"}, []string{"b:9b"}
	if !q.PairNamed(bob, m, "one") || !q.Configure(alice, s) || !q.Lend(bob, m, Person, "c") ||
		!q.Offer(m, "", []Offer{{Name: "b:9b", Tested: true, Context: 4096}, {Name: "a:4b", Tested: true, Context: 4096}, {Name: "c:1b", Tested: true, Context: 4096}, {Name: "untested:1b", Context: 4096}}) {
		t.Fatal("machine")
	}
	g[guest] = Access{Role: "user"}
	models := []ModelInfo{{"b:9b", []Size{Large}}, {"a:4b", []Size{Small}}, {"c:1b", []Size{}}}
	for _, c := range []struct {
		what        string
		a           Actor
		mine, whole bool
	}{{"its owner", bob, true, true}, {"a manager", alice, false, true}, {"somebody it is lent to", guest, false, false}} {
		list := q.Machines(c.a)
		if len(list) != 1 {
			t.Fatalf("%s sees %+v", c.what, list)
		}
		is := list[0]
		if is.Agent != m || is.Name != "one" || is.Owner != bob || is.Mine != c.mine || is.Whole != c.whole || is.State != "ready" {
			t.Errorf("%s sees %+v", c.what, is)
		}
		if c.whole && (!reflect.DeepEqual(is.Models, models) || !reflect.DeepEqual(is.Share, Share{People: []string{"c"}}) || is.Seen.IsZero()) ||
			!c.whole && (is.Models != nil || !reflect.DeepEqual(is.Share, Share{}) || !is.Seen.IsZero()) {
			t.Errorf("%s sees %+v", c.what, is)
		}
	}
	// Who may use it is who holds the right to inference, whoever's it is.
	for _, inference := range []bool{true, false} {
		g[guest] = Access{Role: "user", PersonGrants: map[Area]bool{Inference: inference}}
		if is := q.Machines(guest); len(is) != 1 || is[0].Usable != inference {
			t.Errorf("with the right to inference %v it is %+v", inference, is)
		}
	}
	if !q.Revoke(bob, m) || len(q.Machines(bob)) != 0 || len(q.Machines(alice)) != 0 || len(q.Machines(guest)) != 0 {
		t.Error("a machine that was removed is still listed")
	}
}

// Two versions of Fleet run side by side while an instance is updated, and each
// reads a machine strictly. So its stored form has these fields and no others.
func TestTheStoredFormOfAMachine(t *testing.T) {
	q, m, _ := configured(t)
	if !q.Lend(alice, m, Person, "b") || !q.Lend(alice, m, Group, "team") {
		t.Fatal("lend")
	}
	raw, err := q.Snapshot()
	var state struct{ Machines []json.RawMessage }
	if err != nil || json.Unmarshal(raw, &state) != nil || len(state.Machines) != 1 {
		t.Fatal(err)
	}
	const want = `{"agent":{"Account":"main","ID":"node"},"owner":{"Account":"main","Person":"a","System":false},"name":"Test workstation","size":0,` +
		`"models":[{"name":"secondary:4b","context":8192,"tested":true},{"name":"preferred:4b","context":8192,"tested":true}],` +
		`"share":{"Everyone":false,"People":["b"],"Groups":["team"]},"paused":false,"revoked":false,"seen":"2026-01-01T00:00:00Z"}`
	if string(state.Machines[0]) != want {
		t.Errorf("a machine is stored as\n%s\nwant\n%s", state.Machines[0], want)
	}
}

// Every tested model of the account's machines, once each, by name.
func TestWhatTheMachinesOffer(t *testing.T) {
	q, _, _ := setup()
	for id, models := range map[string][]Offer{
		"one":   {{Name: "b:9b", Tested: true, Context: 4096}, {Name: "a:4b", Tested: true, Context: 4096}},
		"two":   {{Name: "a:4b", Tested: true, Context: 4096}, {Name: "untested:1b", Context: 4096}},
		"three": {{Name: "gone:1b", Tested: true, Context: 4096}},
	} {
		if !q.PairNamed(bob, machine(id), id) || !q.Offer(machine(id), "", models) {
			t.Fatal(id)
		}
	}
	if !q.Revoke(bob, machine("three")) || !q.PairNamed(private, Agent{Account: "client", ID: "x"}, "x") || !q.Offer(Agent{Account: "client", ID: "x"}, "", []Offer{{Name: "other:1b", Tested: true}}) {
		t.Fatal("machines")
	}
	if got := q.Offered("main"); !reflect.DeepEqual(got, []string{"a:4b", "b:9b"}) {
		t.Errorf("the machines offer %q", got)
	}
}
