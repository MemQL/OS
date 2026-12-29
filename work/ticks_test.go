package work

// ticks_test.go -- everybody's work where places decide: the Owner and the Manager see who had
// something done, when, which actions and how each ended. The words are the person's alone.

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"

	"github.com/MemQL/OS/discovery/discoverytest"
)

func TestEverybodysWorkIsSeenWithoutTheirWords(t *testing.T) {
	t.Cleanup(auth.SetPlacesDecide(true))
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
	store.names = map[string]string{"member": "Ana Diaz"}
	at := func(seconds int) string { return stored(began.Add(time.Duration(seconds) * time.Second)) }
	want := map[string]any{"id": first.Goal, "person": "Ana Diaz", "client": "helper", "surface": "chat", "state": "active", "startedAt": at(0), "lastActivityAt": at(2), "steps": 2.0,
		"actions": []any{
			map[string]any{"app": "fleet", "task": "fleetPause.pause", "status": "refused", "refusal": "not_allowed", "errorRef": "", "startedAt": at(0), "finishedAt": at(1)},
			map[string]any{"app": "deployables", "task": "deployableChange.promote", "status": "failed", "refusal": "", "errorRef": "ERR-0123", "startedAt": at(1), "finishedAt": at(2)},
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
