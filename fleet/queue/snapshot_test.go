package queue

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

func reboot(t *testing.T, q *Queue) *Queue {
	t.Helper()
	before, err := q.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	next, err := Restore(before, q.primary, q.now, q.access)
	if err != nil {
		t.Fatal(err)
	}
	after, err := next.Snapshot()
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("unstable repeated snapshot", err)
	}
	return next
}

func configured(t *testing.T) (*Queue, Agent, *time.Time) {
	t.Helper()
	q, now, _ := setup()
	m := machine("node")
	if !q.PairNamed(alice, m, "Test workstation") || !q.Enabled(m) || q.Available(m) {
		t.Fatal("pair did not start offline")
	}
	opts := []Offer{{Name: "secondary:4b", Tested: true, Context: 8192}, {Name: "preferred:4b", Size: Large, Tested: true, Context: 8192}}
	if !q.Offer(m, "Test workstation", opts) || q.Available(m) || q.Ask(alice, sample()).Refused != NoMachine {
		t.Fatal("default must deny all named offers")
	}
	s := DefaultSettings()
	s.Models[Small] = []string{"preferred:4b", "secondary:4b"}
	if q.Configure(bob, s) || !q.Configure(alice, s) {
		t.Fatal("settings permission")
	}
	opts[1].Name = "edited"
	s.Models[Small][0] = "edited"
	got := q.Settings(alice.Account)
	got.Models[Small][0] = "edited"
	if !q.Available(m) || q.Settings(alice.Account).Models[Small][0] != "preferred:4b" {
		t.Fatal("settings aliased")
	}
	return q, m, now
}

func TestSnapshotRestoresAttemptAndOneTimeReply(t *testing.T) {
	q, m, now := configured(t)
	req := sample()
	req.Exact = true
	req.Schema = append([]byte("  "), req.Schema...)
	req.Messages[0].Text = "private payload"
	ticket := q.Ask(alice, req).Ticket
	if ticket == "" {
		t.Fatal("not accepted")
	}
	q = reboot(t, q)
	work, ok := q.Take(m)
	if !ok || work.Model != "preferred:4b" || work.Size != Small || !bytes.Equal(work.Schema, req.Schema) {
		t.Fatal("lost choice or schema")
	}
	q = reboot(t, q)
	if _, ok := q.Take(m); ok || !q.Alive(m, ticket, work.Attempt) {
		t.Fatal("lost active claim")
	}
	data := []byte("  " + answer)
	usage := Usage{Model: work.Model, Seconds: 1.2, TokensIn: 20, TokensOut: 4}
	bad := usage
	bad.Model = "secondary:4b"
	if q.AnswerWith(m, ticket, work.Attempt, data, "", bad) {
		t.Fatal("accepted wrong model")
	}
	if !q.AnswerWith(m, ticket, work.Attempt, data, "", usage) {
		t.Fatal("did not accept")
	}
	q = reboot(t, q)
	if !q.AnswerWith(m, ticket, work.Attempt, data, "", usage) || q.AnswerWith(m, ticket, work.Attempt+1, data, "", usage) {
		t.Fatal("non-idempotent response")
	}
	got := q.Collect(alice, ticket)
	if !bytes.Equal(got.JSON, data) || got.Usage != usage || got.Machine != m || got.Reference != req.Reference {
		t.Fatal("lost result metadata")
	}
	q = reboot(t, q)
	if q.Collect(alice, ticket).Refused != NotAllowed || !q.AnswerWith(m, ticket, work.Attempt, data, "", usage) {
		t.Fatal("collection replay")
	}
	row, ok := q.Receipt(alice, ticket)
	if !ok || row.Usage != usage || row.Machine != m || row.Purpose != req.Purpose || !row.Collected {
		t.Fatal("receipt")
	}
	if _, ok := q.Receipt(bob, ticket); ok {
		t.Fatal("read another actor's receipt")
	}
	encoded, _ := q.Snapshot()
	for _, v := range []string{"private payload", req.Reference, "edit"} {
		if bytes.Contains(encoded, []byte(v)) {
			t.Fatal("retained content")
		}
	}
	*now = now.Add(30 * 24 * time.Hour)
	q = reboot(t, q)
	if _, ok := q.Receipt(alice, ticket); ok {
		t.Fatal("receipt outlived retention")
	}
	q.Ping(m)
	if next := q.Ask(alice, sample()); next.Ticket == ticket || next.Ticket == "" {
		t.Fatal("ticket reused")
	}
}

func TestNamedMachineVisibilityAndRefusals(t *testing.T) {
	q, m, now := configured(t)
	if len(q.Machines(bob)) != 0 || len(q.Machines(guest)) != 0 || len(q.Machines(private)) != 0 {
		t.Fatal("private machine visible")
	}
	if !q.Share(alice, m, Share{People: []string{"b", "c"}}) {
		t.Fatal("share")
	}
	shared := q.Machines(bob)
	if len(shared) != 1 || !shared[0].Online || shared[0].Agent != m || shared[0].Name != "Test workstation" || len(shared[0].Share.People) != 0 || len(q.Machines(guest)) != 0 {
		t.Fatal("catalogue exposed sharing list")
	}
	if !q.Pause(alice, m, true) || q.Enabled(m) || q.Offer(m, "test", nil) {
		t.Fatal("pause ignored")
	}
	q = reboot(t, q)
	if !q.Machines(alice)[0].Paused || !q.Pause(alice, m, false) {
		t.Fatal("pause not durable")
	}
	if !q.Offer(m, "test", []Offer{{Name: "preferred:4b", Context: 8192}}) || q.Available(m) {
		t.Fatal("accepted untested model")
	}
	if !q.Offer(m, "test", []Offer{{Name: "preferred:4b", Tested: true, Context: 8192}}) {
		t.Fatal("offer")
	}
	ticket := q.Ask(alice, sample()).Ticket
	job, _ := q.Take(m)
	if q.AnswerWith(m, ticket, job.Attempt, nil, NotAllowed, Usage{Model: job.Model}) || !q.AnswerWith(m, ticket, job.Attempt, nil, ModelFailed, Usage{Model: job.Model}) {
		t.Fatal("failure status")
	}
	*now = now.Add(3 * time.Minute)
	q = reboot(t, q)
	if q.Available(m) || !q.Enabled(m) || q.Collect(alice, ticket).Refused != ModelFailed {
		t.Fatal("presence or failure not restored")
	}
	if !q.Revoke(alice, m) || reboot(t, q).Enabled(m) {
		t.Fatal("revocation")
	}
}

func TestSnapshotLostRetryAndClock(t *testing.T) {
	q, m, now := configured(t)
	req := sample()
	req.Within = 4 * time.Minute
	ticket := q.Ask(alice, req).Ticket
	job, _ := q.Take(m)
	if !q.Bye(m) {
		t.Fatal("disconnect")
	}
	q = reboot(t, q)
	if q.Available(m) || q.Alive(m, ticket, job.Attempt) {
		t.Fatal("old presence survived")
	}
	if next, ok := q.Take(m); !ok || next.Attempt != 2 || !q.Bye(m) {
		t.Fatal("missing retry")
	}
	q = reboot(t, q)
	if q.Collect(alice, ticket).Refused != MachineLost {
		t.Fatal("retry exceeded")
	}
	q.Ping(m)
	ticket = q.Ask(alice, sample()).Ticket
	*now = now.Add(time.Hour)
	q = reboot(t, q)
	if q.HasContent(ticket) || q.Collect(alice, ticket).Refused != NotAllowed {
		t.Fatal("expired content retained")
	}
}

func TestSnapshotRejectsInvalidData(t *testing.T) {
	q, m, _ := configured(t)
	q.Ask(alice, sample())
	q.Take(m)
	raw, _ := q.Snapshot()
	if _, e := Restore(nil, q.primary, q.now, q.access); e != nil {
		t.Fatal(e)
	}
	if _, e := Restore(raw, "foreign", q.now, q.access); e == nil {
		t.Fatal("primary changed")
	}
	for _, alter := range []func(map[string]any){
		func(d map[string]any) { d["version"] = 99 },
		func(d map[string]any) { d["next"] = 0 },
		func(d map[string]any) { d["machines"] = nil },
		func(d map[string]any) { c := d["calls"].([]any); d["calls"] = append(c, c...) },
		func(d map[string]any) { d["calls"].([]any)[0].(map[string]any)["schema"] = "e30=" },
	} {
		var d map[string]any
		if json.Unmarshal(raw, &d) != nil {
			t.Fatal("bad snapshot")
		}
		alter(d)
		b, _ := json.Marshal(d)
		if _, e := Restore(b, q.primary, q.now, q.access); e == nil {
			t.Fatal("accepted inconsistent data")
		}
	}
}
