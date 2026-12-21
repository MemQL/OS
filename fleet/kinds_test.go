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
// list answers with, a name and two flags. Revoked comes first, so a revoked
// machine, still listed to its owner, is named revoked whatever paused holds;
// any other machine is named by paused. The pause binding offers both of the
// kind's changes of that flag, and revoking, which the kind calls final,
// leaves a machine that is never online and that nothing changes again.
func TestTheMachineKindFollowsTheListedEntries(t *testing.T) {
	if len(objectKinds) != 1 {
		t.Fatal("Fleet declares no machine")
	}
	k := objectKinds[0]
	fields := func() []string {
		var out []string
		for _, s := range k.States {
			out = append(out, s.Field)
		}
		return out
	}()
	if !slices.Equal(fields, []string{"revoked", "paused"}) {
		t.Fatalf("a machine's states are %v", fields)
	}
	owner := queue.Actor{Account: "a", Person: "owner"}
	q := queue.New("a", time.Now, func(queue.Actor) queue.Access { return queue.Access{Role: "owner"} })
	desk, lab := queue.Agent{Account: "a", ID: "desk"}, queue.Agent{Account: "a", ID: "lab"}
	if !q.Pair(owner, desk, queue.Small) || !q.Pair(owner, lab, queue.Small) || !q.Pause(owner, desk, true) {
		t.Fatal("no machines to list")
	}
	// entries answers each listed machine as the list sends it.
	entries := func() map[queue.Agent]map[string]any {
		out := map[queue.Agent]map[string]any{}
		for _, m := range q.Machines(owner) {
			raw, err := json.Marshal(m)
			var entry map[string]any
			if err != nil || json.Unmarshal(raw, &entry) != nil {
				t.Fatalf("a machine is listed as %s", raw)
			}
			if _, ok := entry[k.Title].(string); !ok {
				t.Errorf("an entry has no %s: %s", k.Title, raw)
			}
			for _, field := range fields {
				if _, ok := entry[field].(bool); !ok {
					t.Errorf("an entry does not hold %s as a flag: %s", field, raw)
				}
			}
			out[m.Agent] = entry
		}
		if len(out) != 2 {
			t.Fatalf("the machines list answered %v", out)
		}
		return out
	}
	named := func(entry map[string]any) (string, any) {
		s, v, ok := k.StateOf(entry)
		if !ok {
			t.Fatalf("%v names no state", entry)
		}
		return s.Field, v.Value
	}
	listed := entries()
	if field, value := named(listed[desk]); field != "paused" || value != true {
		t.Errorf("a paused machine is named %s %v", field, value)
	}
	if field, value := named(listed[lab]); field != "paused" || value != false {
		t.Errorf("a running machine is named %s %v", field, value)
	}

	var offered []string
	for _, paused := range []bool{false, true} {
		choices := pauseChoice(context.Background(), discovery.Request{Facts: machineChoices{own: true, paused: paused}})
		if len(choices) != 1 || choices[0].Fixed["paused"] != !paused {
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

	if !q.Revoke(owner, desk) || !q.Revoke(owner, lab) {
		t.Fatal("the owner could not revoke the machines")
	}
	listed = entries()
	for agent, paused := range map[queue.Agent]bool{desk: true, lab: false} {
		entry := listed[agent]
		if entry["paused"] != paused || entry["online"] != false || entry["available"] != false {
			t.Errorf("a revoked machine is listed as %v", entry)
		}
		if field, value := named(entry); field != "revoked" || value != true {
			t.Errorf("a revoked machine, paused %v, is named %s %v", paused, field, value)
		}
		if q.Pause(owner, agent, false) || q.Pause(owner, agent, true) || q.Revoke(owner, agent) || q.Pair(owner, agent, queue.Small) {
			t.Error("a revoked machine changed again")
		}
	}
}
