package queue

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func TestDefaultDenyAndPreferredModelAcrossMachines(t *testing.T) {
	q, small, _ := configured(t)
	large := machine("large")
	if !q.PairNamed(alice, large, "Second") || !q.Offer(large, "", []Offer{{Name: "other:9b", Tested: true, Context: 4096, Size: Small}}) {
		t.Fatal("second machine")
	}
	s := q.Settings(alice.Account)
	s.Models[Medium] = []string{"other:9b"}
	if !q.Configure(alice, s) {
		t.Fatal("settings")
	}
	a := q.Ask(alice, sample())
	if _, ok := q.Take(large); ok {
		t.Fatal("larger machine bypassed idle small model")
	}
	first, ok := q.Take(small)
	if !ok || first.Ticket != a.Ticket {
		t.Fatal("smaller model not selected")
	}
	b := q.Ask(alice, sample())
	second, ok := q.Take(large)
	if !ok || second.Size != Medium || second.Model != "other:9b" || second.Ticket != b.Ticket {
		t.Fatal("larger fallback when small busy")
	}
	if !q.Bye(small) {
		t.Fatal("disconnect")
	}
	request := sample()
	request.Exact = true
	if q.Ask(alice, request).Refused != NoMachine {
		t.Fatal("trusted caller-supplied size")
	}
	if !q.Offer(large, "", nil) || q.Available(large) || q.Alive(large, second.Ticket, second.Attempt) {
		t.Fatal("withdrawn model used")
	}
}

func TestInvalidLimitsAndAdvertisementsFailClosed(t *testing.T) {
	q, m, _ := configured(t)
	for _, mutate := range []func(*Settings){
		func(s *Settings) { s.PerPerson = 0 },
		func(s *Settings) { s.Models[Large] = s.Models[Small] },
		func(s *Settings) { s.Models[0] = []string{"other"} },
		func(s *Settings) { s.Models[Small] = []string{"please send raw credentials"} },
		func(s *Settings) { s.PollSeconds = 26 },
		func(s *Settings) { s.Heartbeat = s.LostAfter },
		func(s *Settings) { s.MaxAttempts = 3 },
		func(s *Settings) { s.ContentFor = 3601 },
		func(s *Settings) { s.ReceiptsFor = 3600 * 24 * 31 },
	} {
		s := q.Settings(alice.Account)
		mutate(&s)
		if q.Configure(alice, s) || !q.Available(m) {
			t.Fatal("invalid settings committed")
		}
	}
	if q.Offer(m, "bad\nname", nil) || q.Offer(m, "", []Offer{{Name: "other", Speed: math.Inf(1)}}) || q.Offer(m, "", []Offer{{Name: "same"}, {Name: "same"}}) || !q.Available(m) {
		t.Fatal("accepted bad offer")
	}
	if q.Settings(private.Account).Models[Small] != nil {
		t.Fatal("cross-account catalogue")
	}
	work := machine("old")
	if !q.Pair(alice, work, Small) || q.Offer(work, "", []Offer{{Name: "preferred:4b", Tested: true, Context: 1024}}) {
		t.Fatal("invalid conversion")
	}
	reboot(t, q)
}

func TestAccountLimitsAndAttemptLossAfterRestore(t *testing.T) {
	q, m, now := configured(t)
	s := q.Settings(alice.Account)
	s.MaxAttempts = 1
	s.PerPerson = 1
	s.PerHour = 2
	s.AnswerWithin = 45
	s.MaxWithin = 60
	s.Heartbeat = 5
	s.LostAfter = 15
	s.ReceiptsFor = 3600
	if !q.Configure(alice, s) {
		t.Fatal("configure")
	}
	req := sample()
	req.Within = 61 * time.Second
	if q.Ask(alice, req).Refused != TooLarge {
		t.Fatal("max deadline")
	}
	ticket := q.Ask(alice, sample()).Ticket
	q = reboot(t, q)
	job, ok := q.Take(m)
	if !ok || !job.Deadline.Equal(now.Add(45*time.Second)) || q.Ask(alice, sample()).Refused != Busy {
		t.Fatal("limits not applied")
	}
	*now = now.Add(15 * time.Second)
	q = reboot(t, q)
	if q.Collect(alice, ticket).Refused != MachineLost || q.Available(m) {
		t.Fatal("ignored lost heartbeat")
	}
	q.Ping(m)
	t2 := q.Ask(alice, sample()).Ticket
	if !q.Cancel(alice, t2) || reboot(t, q).Ask(alice, sample()).Refused != Busy {
		t.Fatal("hourly limit")
	}
	*now = now.Add(time.Hour)
	q = reboot(t, q)
	if q.HasReceipt(ticket) || q.HasReceipt(t2) {
		t.Fatal("custom receipt duration")
	}
}

func TestStorageRowsRestoreWithoutHistoricalReceipts(t *testing.T) {
	q, m, now := configured(t)
	for i := 0; i < 12; i++ {
		ticket := q.Ask(alice, sample()).Ticket
		if !q.Cancel(alice, ticket) {
			t.Fatal(i)
		}
		q.Collect(alice, ticket)
	}
	*now = now.Add(2 * time.Hour)
	q.Ping(m)
	one := q.Ask(alice, sample()).Ticket
	two := q.Ask(alice, sample()).Ticket
	raw, err := q.Snapshot()
	var state State
	if err != nil || json.Unmarshal(raw, &state) != nil || state.Next != 14 {
		t.Fatal("state")
	}
	state.Calls = []StoredCall{state.Calls[13], state.Calls[12]}
	raw, err = json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := Restore(raw, q.primary, q.now, q.access)
	if err != nil {
		t.Fatal(err)
	}
	job, ok := restored.Take(m)
	if !ok || job.Ticket != one || job.Ticket == two || restored.Ask(alice, sample()).Ticket != "15" {
		t.Fatal("ticket sequence lost")
	}
}

func TestMachineLabelIsOwnerOnly(t *testing.T) {
	a := Actor{Account: "self", Person: "one"}
	id := Agent{Account: "self", ID: "1"}
	q := New("self", time.Now, func(Actor) Access { return Access{Role: "owner"} })
	if !q.PairNamed(a, id, "one") || q.Rename(Actor{Account: "self", Person: "two"}, id, "changed") || q.Rename(a, id, "") || !q.Rename(a, id, "two") || q.Machines(a)[0].Name != "two" {
		t.Fatal("rename")
	}
}

func TestOfferTooSmallAndUnpauseNeedsContact(t *testing.T) {
	q, m, _ := configured(t)
	if !q.Offer(m, "", []Offer{{Name: "preferred:4b", Tested: true, Context: 1}}) {
		t.Fatal("advertisement")
	}
	if q.Ask(alice, sample()).Refused != TooLarge {
		t.Fatal("tiny context")
	}
	if !q.Pause(alice, m, true) || !q.Pause(alice, m, false) {
		t.Fatal("pause")
	}
	if q.Available(m) {
		t.Fatal("unpause resurrected old presence")
	}
}
