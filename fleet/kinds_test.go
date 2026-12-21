package fleet

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet/queue"
)

// A machine has no read: the kind names fields of each entry the machines
// list answers with, a name and a paused flag. The pause binding offers both
// of the kind's changes of that flag, and revoking, which the kind calls
// final, leaves a machine that is never online and that nothing changes
// again.
func TestTheMachineKindFollowsTheListedEntries(t *testing.T) {
	if len(objectKinds) != 1 || objectKinds[0].State == nil {
		t.Fatal("Fleet declares no machine with a state")
	}
	k := objectKinds[0]
	owner := queue.Actor{Account: "a", Person: "owner"}
	q := queue.New("a", time.Now, func(queue.Actor) queue.Access { return queue.Access{Role: "owner"} })
	desk := queue.Agent{Account: "a", ID: "desk"}
	if !q.Pair(owner, desk, queue.Small) || !q.Pause(owner, desk, true) {
		t.Fatal("no machine to list")
	}
	raw, err := json.Marshal(q.Machines(owner))
	var entries []map[string]any
	if err != nil || json.Unmarshal(raw, &entries) != nil || len(entries) != 1 {
		t.Fatalf("the machines list answered %s", raw)
	}
	if _, ok := entries[0][k.Title].(string); !ok {
		t.Errorf("an entry has no %s: %s", k.Title, raw)
	}
	if paused, ok := entries[0][k.State.Field].(bool); !ok || !paused {
		t.Errorf("an entry's %s is not the flag it holds: %s", k.State.Field, raw)
	}

	var offered []string
	for _, paused := range []bool{false, true} {
		choices := pauseChoice(context.Background(), discovery.Request{Facts: machineChoices{own: true, paused: paused}})
		if len(choices) != 1 || choices[0].Fixed[k.State.Field] != !paused {
			t.Fatalf("a machine paused %v is offered %+v", paused, choices)
		}
		intent := choices[0].Intent
		if intent == "" {
			intent = "pause"
		}
		offered = append(offered, "fleetPause."+intent)
	}
	for _, id := range offered {
		if !slices.Contains(k.Changes, id) {
			t.Errorf("the kind does not name %s", id)
		}
	}

	for _, id := range k.Final {
		if id != "fleetRevoke.revoke" && id != "fleetManageRevoke.revoke" {
			t.Fatalf("%s is no revocation", id)
		}
	}
	for _, id := range k.Changes {
		if !slices.Contains(offered, id) && !slices.Contains(k.Final, id) {
			t.Errorf("the kind names %s, which neither pauses, resumes nor revokes a machine", id)
		}
	}
	if !q.Revoke(owner, desk) {
		t.Fatal("the owner could not revoke the machine")
	}
	if q.Pause(owner, desk, false) || q.Pause(owner, desk, true) || q.Revoke(owner, desk) || q.Pair(owner, desk, queue.Small) {
		t.Error("a revoked machine changed again")
	}
	for _, m := range q.Machines(owner) {
		if m.Agent == desk && (m.Online || m.Available || !m.Revoked) {
			t.Errorf("a revoked machine is listed as %+v", m)
		}
	}
}
