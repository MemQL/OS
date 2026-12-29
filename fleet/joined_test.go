package fleet

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/fleet/queue"
)

// A machine that joined with one touch is a machine like any other. It has the
// day it was added, so that the words of a later touch tell it from another one,
// and its owner lends, renames and removes it. Its name came from the press.
func TestAMachineThatJoinedIsLikeAnyOther(t *testing.T) {
	discoverytest.BothWays(t, testAMachineThatJoinedIsLikeAnyOther)
}

func testAMachineThatJoinedIsLikeAnyOther(t *testing.T) {
	yard, y, page := withAYard(t)
	pressNamed(t, yard, "u1", "self", "Front desk")
	mac := studio()
	mac.begin(t, yard)
	page.touch(mac.request, "u1")
	_, answer := mac.claim(yard)
	id, _ := answer["id"].(string)
	key, _ := answer["key"].(string)
	_, kept, _ := strings.Cut(y.kept.keys[digest(key)], " ")
	if id == "" || kept == "" {
		t.Fatalf("the Mac is told %v", answer)
	}

	p, store := withOneMachine(t)
	store.stored = y.kept.last
	store.reads = map[string]any{"SELECT id,hardware FROM fleet_device": []driver.Value{id, kept}}
	helper := through(ownersCall(map[string]any{"class": "assistant"}), theOwner)
	does := func(method string, args map[string]any) (m queue.StoredMachine) {
		t.Helper()
		args["id"], store.changed = id, nil
		if _, err := p.run(helper, method, args); err != nil || json.Unmarshal(store.changed, &m) != nil {
			t.Fatalf("%s: %v, and the machine is %s", method, err, store.changed)
		}
		store.stored = store.changed
		return m
	}
	const added = `It was added on 2 January 2026, and has "Apple M4 Max" and 64 GiB.`
	to, name := map[string]any{"id": id, "capability": "inference", "kind": "group", "who": "g1"}, `the group "Studio"`
	want := queue.Share{Groups: []string{"g1"}}
	if auth.PlacesDecide() { // where nothing is lent to a group
		to["kind"], to["who"], name = "person", "u3", `"Ben Ito"`
		want = queue.Share{People: []string{"u3"}}
	}
	var w words
	if payload(t, p, helper, "lendSays", to, &w); w.Says != `Let `+name+` use inference on "Front desk".` || w.Details[0] != added {
		t.Errorf("lending it is approved as %q", w)
	}
	if m := does("lend", to); !reflect.DeepEqual(m.Share.Groups, want.Groups) || want.Groups == nil && !reflect.DeepEqual(m.Share.People, want.People) {
		t.Errorf("it is lent to %+v", m.Share)
	}
	if m := does("rename", map[string]any{"name": "Reading room"}); m.Name != "Reading room" {
		t.Errorf("it is called %q", m.Name)
	}
	if payload(t, p, helper, "removeSays", map[string]any{"id": id}, &w); w.Says != `Remove your machine "Reading room" from the fleet.` || w.Details[0] != added {
		t.Errorf("removing it is approved as %q", w)
	}
	if m := does("remove", map[string]any{}); !m.Revoked || !store.shut {
		t.Errorf("after it was removed it is %+v, and its key is shut: %v", m, store.shut)
	}
}

// The name that a person chooses when they press "Add machine" and the one that
// they give a machine later are held to one rule. Only the press can be without.
func TestANameIsHeldToOneRule(t *testing.T) { discoverytest.BothWays(t, testANameIsHeldToOneRule) }

func testANameIsHeldToOneRule(t *testing.T) {
	p, _ := withOneMachine(t)
	for _, name := range []string{"Front desk", `<b>"Ana's"</b>`, "ستوديو", " x ", strings.Repeat("n", 120), strings.Repeat("é", 60),
		" ", "a\nb", "a\x00b", "\xff", strings.Repeat("n", 121), strings.Repeat("é", 61)} {
		_, press := p.run(ownersCall(nil), "expect", map[string]any{"name": name})
		_, rename := p.run(ownersCall(nil), "rename", map[string]any{"id": "m1", "name": name})
		if want := queue.ValidName(name); (press == nil) != want || (rename == nil) != want || !want && (!errors.Is(press, memql.ErrInvalidArgument) || !errors.Is(rename, memql.ErrInvalidArgument)) {
			t.Errorf("%q: pressing %v, renaming %v, and the rule says %v", name, press, rename, want)
		}
	}
}

// What gives access or cannot be undone is done for an assistant only when the
// person approved it. The words that they read before are there without that.
func TestNothingWithATouchRunsWithoutIt(t *testing.T) {
	discoverytest.BothWays(t, testNothingWithATouchRunsWithoutIt)
}

func testNothingWithATouchRunsWithoutIt(t *testing.T) {
	p, store := withOneMachine(t)
	helper := auth.ContextWithAssistantSession(ownersCall(map[string]any{"class": "assistant"}), auth.AssistantCaller{UserID: theOwner, SessionID: "s1", Label: "helper", Account: "self"})
	for change, words := range map[string]string{"lend": "lendSays", "remove": "removeSays"} {
		if _, err := p.run(helper, change, asked[change]); !errors.Is(err, memql.ErrCapabilityNotHeld) || store.changed != nil {
			t.Errorf("%s without an approval: %v, and it wrote %s", change, err, store.changed)
		}
		if _, err := p.run(helper, words, asked[words]); err != nil {
			t.Errorf("%s before the approval: %v", words, err)
		}
	}
}
