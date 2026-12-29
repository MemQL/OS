package work

// ticks_test.go -- everybody's work where places decide: the Owner and the Manager see who had
// something done, when, which actions and how each ended. The words are the person's alone.

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/discovery/discoverytest"
)

// registered puts two apps in the catalogue, of which one offers fleetPause.pause and its other
// form fleetPause.resume.
func registered() {
	if _, _, ok := discovery.Registered("fleet"); ok {
		return
	}
	discovery.Register(discovery.App{ID: "fleet", Domain: "fleet", Resource: "app:fleet", Tasks: []discovery.Binding{{Channel: "builtin", Operation: "fleetPause", Intent: "pause",
		Offered: &discovery.Offered{Action: &discovery.OfferedAction{Intents: []discovery.OfferedIntent{{Intent: "resume", Effect: "Resume it."}}}}}}})
	discovery.Register(discovery.App{ID: "deployables", Domain: "deployables", Resource: "app:deployables"})
}

func TestOnlyARegisteredTaskIsKnown(t *testing.T) {
	registered()
	for at, want := range map[[2]string]bool{{"fleet", "fleetPause.pause"}: true, {"fleet", "fleetPause.resume"}: true, {"fleet", "fleetPause.stop"}: false,
		{"fleet", "fleetPause"}: false, {"fleet", ""}: false, {"deployables", "fleetPause.pause"}: false, {"", "fleetPause.pause"}: false} {
		if got := discovery.RegisteredTask(at[0], at[1]); got != want {
			t.Errorf("%v is known: %t", at, got)
		}
	}
}

// What is done on a page is offered under the name of the change, which comes with the record.
func TestAChangeOnAPageHasItsFixedName(t *testing.T) {
	discovery.Register(discovery.App{ID: "pages", Domain: "pages", Resource: "app:pages", Tasks: []discovery.Binding{
		{Channel: "builtin", Operation: "pageChange", Intent: "apply", Variants: func(context.Context, discovery.Request) []discovery.Variant { return nil }},
		{Channel: "builtin", Operation: "pageClose", Intent: "close"}}})
	for task, want := range map[string]string{"pageChange.promote": "pageChange.apply", "pageChange.apply": "pageChange.apply", "pageChange.read this": "pageChange.apply",
		"pageChange": "", "pageClose.close": "pageClose.close", "pageClose.other": "", "other.apply": "", "": ""} {
		if got := discovery.TaskNamed("pages", task); got != want {
			t.Errorf("%q is called %q, want %q", task, got, want)
		}
	}
}

func TestEverybodysWorkIsSeenWithoutTheirWords(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
	registered()
	r, store, now := fixture()
	r.engine = discoverytest.Instance(t, auth.RoleOwner, false, "", slices.Concat(
		discoverytest.OnTheTeam("manager", auth.PlaceManager), discoverytest.OnTheTeam("member", auth.PlaceMember, "deployables/see", "campaigns/see"))...)
	began := *now
	theirs := Origin{Person: "member", Account: "self", Client: "helper", Surface: "chat", Statement: "Please pause the shop of my cousin"}
	first := begin(t, r, theirs, Step{App: "fleet", Task: "fleetPause.pause", Record: "the-record"})
	*now = now.Add(time.Second)
	end(t, r, first, "refused", "not_allowed", "")
	theirs.Goal, theirs.Run = first.Goal, first.Run
	second := begin(t, r, theirs, Step{App: "deployables", Task: "deployableChange.promote"})
	*now = now.Add(time.Second)
	end(t, r, second, "failed", "", "ERR-0123")
	third := begin(t, r, theirs, Step{App: "call-this-number", Task: "or.read-this"})
	*now = now.Add(time.Second)
	end(t, r, third, "refused", "not_offered", "")
	store.names = map[string]string{"member": "Ana Diaz"}
	at := func(seconds int) string { return stored(began.Add(time.Duration(seconds) * time.Second)) }
	want := map[string]any{"id": first.Goal, "person": "Ana Diaz", "client": "helper", "surface": "chat", "state": "active", "startedAt": at(0), "lastActivityAt": at(3), "steps": 3.0,
		"actions": []any{
			map[string]any{"app": "fleet", "task": "fleetPause.pause", "status": "refused", "refusal": "not_allowed", "errorRef": "", "startedAt": at(0), "finishedAt": at(1)},
			// Only the names that an app has registered are shown: anything can stand in the others.
			map[string]any{"app": "deployables", "task": "", "status": "failed", "refusal": "", "errorRef": "ERR-0123", "startedAt": at(1), "finishedAt": at(2)},
			map[string]any{"app": "", "task": "", "status": "refused", "refusal": "not_offered", "errorRef": "", "startedAt": at(2), "finishedAt": at(3)},
		}}
	for who, role := range map[string]auth.Role{discoverytest.Person: auth.RoleOwner, "manager": auth.RoleManager} {
		page, err := ask(discoverytest.CallOf("v1:identity:user:"+who, role, "self", nil), r, "account", nil)
		if err != nil {
			t.Errorf("%s: %v", who, err)
			continue
		}
		if got := page["records"].([]any); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("%s reads\n%v, want\n%v", who, got, want)
		}
		if all, _ := json.Marshal(page); strings.Contains(string(all), "cousin") || strings.Contains(string(all), "statement") || strings.Contains(string(all), "the-record") {
			t.Errorf("%s is told the words: %s", who, all)
		}
	}
	store.names = nil
	page, err := ask(discoverytest.CallOf("v1:identity:user:"+discoverytest.Person, auth.RoleOwner, "self", nil), r, "account", nil)
	if err != nil || !slices.Equal(listed(t, page, "person"), []string{discovery.NoName}) {
		t.Errorf("somebody who gave no name: %v %v", page, err)
	}
	member := discoverytest.CallOf("v1:identity:user:member", auth.RoleMember, "self", nil)
	store.reads = nil
	if got, err := ask(member, r, "account", nil); got != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) || len(store.reads) != 0 {
		t.Errorf("a member: %v %v, after reading %v", got, err, store.reads)
	}
	// Their own they read as before, words and all.
	if got, err := ask(member, r, "mine", nil); err != nil || !slices.Equal(listed(t, got, "statement"), []string{theirs.Statement}) || strings.Contains(strings.Join(listed(t, got, "actions"), ""), "fleet") {
		t.Errorf("a member's own: %v %v", got, err)
	}
	// Nor does an agent provider of the Owner get everybody's.
	if got, err := ask(discoverytest.AssistantIn(auth.RoleOwner, "self"), r, "account", nil); got != nil || !errors.Is(err, memql.ErrCapabilityNotHeld) {
		t.Errorf("the Owner's agent provider: %v %v", got, err)
	}
}
