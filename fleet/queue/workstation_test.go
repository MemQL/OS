package queue

import "testing"

func TestDrainedForReplacement(t *testing.T) {
	q, _, _ := setup()
	id := Agent{Account: alice.Account, ID: "test"}
	if q.Drained(alice, id) || !q.Pair(alice, id, Small) || q.Drained(alice, id) {
		t.Fatal("missing or running")
	}
	if !q.Pause(alice, id, true) || q.Drained(bob, id) || !q.Drained(alice, id) {
		t.Fatal("pause and authority")
	}
	q.calls["test"] = &call{machine: id}
	if q.Drained(alice, id) {
		t.Fatal("still has work")
	}
	delete(q.calls, "test")
	if !q.Revoke(alice, id) || q.Drained(alice, id) {
		t.Fatal("removed")
	}
}
