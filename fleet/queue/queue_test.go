package queue

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var alice = Actor{Account: "main", Person: "a"}
var bob = Actor{Account: "main", Person: "b"}
var private = Actor{Account: "client", Person: "a"}
var guest = Actor{Account: "main", Person: "c"}
var service = Actor{Account: "main", System: true}

const answer = `{"edit":"keep"}`

func sample() Request {
	return Request{Purpose: "preview", Reference: "only-for-caller", Size: Small, Messages: []Message{{Role: "user", Text: "synthetic"}}, Schema: json.RawMessage(`{"type":"object","properties":{"edit":{"type":"string","enum":["keep","change"]}},"additionalProperties":false,"required":["edit"]}`)}
}
func setup() (*Queue, *time.Time, map[Actor]Access) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	grants := map[Actor]Access{
		alice: {Role: "owner"}, bob: {Role: "developer"}, private: {Role: "owner"}, guest: {Role: "viewer", Groups: []string{"team"}},
	}
	return New("main", func() time.Time { return now }, func(a Actor) Access { return grants[a] }), &now, grants
}
func machine(id string) Agent { return Agent{Account: "main", ID: id} }
func TestAreasAndPrecedence(t *testing.T) {
	for role, want := range map[string]string{"owner": "11111", "developer": "11110", "admin": "11010", "user": "11010", "viewer": "00010", "unknown": "00000"} {
		for i, area := range []Area{Read, Machines, Lend, Inference, Manage} {
			if (Access{Role: role}).Allows(area) != (want[i] == '1') {
				t.Error(role, area)
			}
		}
	}
	a := Access{Role: "owner", GroupGrants: map[Area]bool{Inference: false}}
	if a.Allows(Inference) {
		t.Error("ignored group refusal")
	}
	a.PersonGrants = map[Area]bool{Inference: true}
	if !a.Allows(Inference) || a.Allows(Area("other")) {
		t.Error("incorrect grant precedence")
	}
}
func TestPrivateSharingAndCurrentGrants(t *testing.T) {
	q, now, g := setup()
	m := machine("one")
	if !q.Pair(bob, m, Medium) || q.Pair(alice, m, Large) {
		t.Fatal("pairing overwrote owner")
	}
	if q.Pair(guest, machine("viewer"), Small) {
		t.Fatal("viewer paired")
	}
	if q.Share(alice, m, Share{Everyone: true}) {
		t.Fatal("non-owner lent")
	}
	if q.Ask(alice, sample()).Refused != NoMachine || q.Ask(private, sample()).Refused != NoMachine {
		t.Fatal("private leak")
	}
	if !q.Share(bob, m, Share{Groups: []string{"team"}}) {
		t.Fatal("share")
	}
	req := sample()
	if q.Ask(guest, req).Refused != NoMachine {
		t.Fatal("own-only by default")
	}
	req.Any = true
	if q.Ask(private, req).Refused != NoMachine || q.Ask(service, req).Refused != NoMachine {
		t.Fatal("sharing scope")
	}
	req.Exact = true
	if q.Ask(guest, req).Refused != NoMachine {
		t.Fatal("wrong model size")
	}
	req.Exact = false
	ticket := q.Ask(guest, req).Ticket
	if ticket == "" {
		t.Fatal("viewer unable to ask")
	}
	g[guest] = Access{Role: "viewer"}
	if _, ok := q.Take(m); ok {
		t.Fatal("stale group")
	}
	if !q.Share(bob, m, Share{People: []string{"c"}}) {
		t.Fatal("share person")
	}
	g[guest] = Access{Role: "viewer", PersonGrants: map[Area]bool{Inference: false}}
	if _, ok := q.Take(m); ok || q.Ask(guest, req).Refused != NotAllowed {
		t.Fatal("denied user admitted")
	}
	g[guest] = Access{Role: "viewer"}
	if _, ok := q.Take(m); !ok {
		t.Fatal("named person")
	}
	if !q.Cancel(guest, ticket) {
		t.Fatal("cancel")
	}
	if !q.Share(bob, m, Share{Everyone: true}) {
		t.Fatal("account share")
	}
	if q.Ask(private, req).Refused != NoMachine || q.Ask(Actor{Account: "client", System: true}, req).Refused != NotAllowed {
		t.Fatal("account crossed")
	}
	if q.Ask(service, req).Ticket == "" {
		t.Fatal("service call")
	}
	*now = now.Add(3 * time.Second)
	if _, ok := q.Take(m); !ok {
		t.Fatal("everyone share")
	}
}
func TestRacePrivacyAndSingleCollection(t *testing.T) {
	q, _, _ := setup()
	one, two := machine("one"), machine("two")
	q.Pair(alice, one, Small)
	q.Pair(alice, two, Small)
	req := sample()
	ticket := q.Ask(alice, req).Ticket
	req.Messages[0].Text = "changed"
	req.Schema[0] = '['
	var wg sync.WaitGroup
	ch := make(chan Agent, 2)
	var job Work
	var lock sync.Mutex
	for _, m := range []Agent{one, two} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v, ok := q.Take(m); ok {
				ch <- m
				lock.Lock()
				job = v
				lock.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(ch) != 1 {
		t.Fatal("wanted one claim", len(ch))
	}
	winner := <-ch
	if job.Messages[0].Text != "synthetic" || job.Schema[0] != '{' {
		t.Fatal("caller mutated stored input")
	}
	data, _ := json.Marshal(job)
	if strings.Contains(string(data), "only-for-caller") || strings.Contains(string(data), "main") {
		t.Fatal("disclosed identity")
	}
	job.Schema[0] = '['
	if q.Answer(machine("unknown"), ticket, job.Attempt, []byte(answer)) {
		t.Fatal("other machine answered")
	}
	if !q.Answer(winner, ticket, job.Attempt, []byte(answer)) {
		t.Fatal("lost answer")
	}
	if q.Collect(bob, ticket).Refused != NotAllowed || q.Collect(private, ticket).Refused != NotAllowed {
		t.Fatal("read by another actor")
	}
	if got := q.Collect(alice, ticket); string(got.JSON) != answer {
		t.Fatal(got)
	}
	if q.Collect(alice, ticket).JSON != nil || q.HasContent(ticket) {
		t.Fatal("response retained")
	}
}
func TestExpiryPauseLossAndRevocation(t *testing.T) {
	q, now, _ := setup()
	a, b := machine("one"), machine("two")
	q.Pair(alice, a, Small)
	q.Pair(bob, b, Small)
	q.Share(bob, b, Share{Everyone: true})
	req := sample()
	req.Any = true
	req.Within = 5 * time.Minute
	ticket := q.Ask(alice, req).Ticket
	if _, ok := q.Take(b); ok {
		t.Fatal("no head start")
	}
	*now = now.Add(3 * time.Second)
	first, ok := q.Take(b)
	if !ok {
		t.Fatal("shared machine never got work")
	}
	if !q.Alive(b, ticket, first.Attempt) {
		t.Fatal("alive")
	}
	*now = now.Add(91 * time.Second)
	second, ok := q.Take(a)
	if !ok || second.Attempt == first.Attempt {
		t.Fatal("lost job not requeued")
	}
	if q.Answer(b, ticket, first.Attempt, []byte(answer)) {
		t.Fatal("stale attempt")
	}
	*now = now.Add(91 * time.Second)
	if q.Collect(alice, ticket).Refused != MachineLost {
		t.Fatal("twice lost")
	}
	if q.Ask(alice, sample()).Refused != NoMachine {
		t.Fatal("stale presence")
	}
	q.Ping(a)
	q.Pause(alice, a, true)
	if q.Ask(alice, sample()).Refused != NoMachine {
		t.Fatal("paused")
	}
	q.Pause(alice, a, false)
	req = sample()
	req.Within = time.Second
	ticket = q.Ask(alice, req).Ticket
	*now = now.Add(time.Second)
	if q.Collect(alice, ticket).Refused != Expired {
		t.Fatal("deadline")
	}
	ticket = q.Ask(alice, sample()).Ticket
	job, _ := q.Take(a)
	if q.Revoke(bob, a) || !q.Revoke(alice, a) || q.Ping(a) || q.Alive(a, ticket, job.Attempt) || q.Answer(a, ticket, job.Attempt, []byte(answer)) {
		t.Fatal("revocation")
	}
	if !q.Revoke(alice, b) {
		t.Fatal("manager cannot revoke")
	}
}
func TestLimitsValidationAndRetention(t *testing.T) {
	q, now, _ := setup()
	m := machine("one")
	q.Pair(alice, m, Small)
	req := sample()
	req.Messages[0].Text = strings.Repeat("a", 32769)
	if q.Ask(alice, req).Refused != TooLarge {
		t.Fatal("oversize")
	}
	req = sample()
	req.Schema = json.RawMessage(`{"$ref":"remote"}`)
	if q.Ask(alice, req).Refused != BadSchema {
		t.Fatal("unsupported schema")
	}
	for _, bad := range []string{`{"edit":"unknown"}`, `{"edit":"change","edit":"keep"}`, strings.Repeat(" ", 16385) + answer} {
		ticket := q.Ask(alice, sample()).Ticket
		w, ok := q.Take(m)
		if !ok || !q.Answer(m, ticket, w.Attempt, []byte(bad)) {
			t.Fatal("failed to record refusal")
		}
		if q.Collect(alice, ticket).Refused != ModelFailed {
			t.Fatal("illegal model answer accepted")
		}
	}
	for i := 0; i < 5; i++ {
		if q.Ask(alice, sample()).Ticket == "" {
			t.Fatal("unexpected quota")
		}
	}
	if q.Ask(alice, sample()).Refused != Busy {
		t.Fatal("no limit")
	}
	w, _ := q.Take(m)
	if _, ok := q.Take(m); ok {
		t.Fatal("concurrent work")
	}
	if !q.Answer(m, w.Ticket, w.Attempt, []byte(answer)) {
		t.Fatal("answer")
	}
	*now = now.Add(time.Hour)
	q.Sweep()
	if q.HasContent(w.Ticket) || !q.HasReceipt(w.Ticket) {
		t.Fatal("retention")
	}
	*now = now.Add(30 * 24 * time.Hour)
	q.Sweep()
	if q.HasReceipt(w.Ticket) {
		t.Fatal("receipt retained")
	}
}

func TestCurrentRightsOnInFlightWork(t *testing.T) {
	q, _, grants := setup()
	m := machine("borrowed")
	q.Pair(bob, m, Small)
	people := []string{"a"}
	q.Share(bob, m, Share{People: people})
	people[0] = "different"
	req := sample()
	req.Any = true
	ticket := q.Ask(alice, req).Ticket
	if ticket == "" {
		t.Fatal("share was aliased")
	}
	job, ok := q.Take(m)
	if !ok {
		t.Fatal("share")
	}
	grants[bob] = Access{Role: "admin"}
	if q.Answer(m, ticket, job.Attempt, []byte(answer)) || q.Alive(m, ticket, job.Attempt) {
		t.Fatal("owner no longer holds lend")
	}
	grants[bob] = Access{Role: "developer"}
	other := machine("own")
	q.Pair(alice, other, Small)
	retry, ok := q.Take(other)
	if !ok || retry.Attempt != 2 {
		t.Fatal("missing retry")
	}
	if q.Answer(m, ticket, retry.Attempt, []byte(answer)) {
		t.Fatal("wrong assignee")
	}
	body := []byte(answer)
	if !q.Answer(other, ticket, retry.Attempt, body) {
		t.Fatal("valid answer")
	}
	body[0] = '['
	grants[alice] = Access{Role: "viewer", PersonGrants: map[Area]bool{Inference: false}}
	if q.Collect(alice, ticket).Refused != NotAllowed {
		t.Fatal("denied actor collected")
	}
	grants[alice] = Access{Role: "viewer"}
	if string(q.Collect(alice, ticket).JSON) != answer {
		t.Fatal("answer aliased")
	}
}

func TestWindowLimitsAndAccountBoundary(t *testing.T) {
	q, now, g := setup()
	m := machine("one")
	q.Pair(alice, m, Small)
	q.Share(alice, m, Share{Everyone: true})
	for i := 0; i < 60; i++ {
		ticket := q.Ask(alice, sample()).Ticket
		if ticket == "" || !q.Cancel(alice, ticket) {
			t.Fatal("lost call", i)
		}
	}
	if q.Ask(alice, sample()).Refused != Busy {
		t.Fatal("hour limit")
	}
	*now = now.Add(time.Hour)
	q.Ping(m)
	if q.Ask(alice, sample()).Ticket == "" {
		t.Fatal("hour did not reset")
	}
	req := sample()
	req.Any = true
	for i := 0; i < 199; i++ {
		a := Actor{Account: "main", Person: strconv.Itoa(i)}
		g[a] = Access{Role: "user"}
		if q.Ask(a, req).Ticket == "" {
			t.Fatal("below threshold", i)
		}
	}
	if q.Ask(guest, req).Refused != Busy {
		t.Fatal("account limit")
	}
	q.Pair(private, Agent{Account: "client", ID: "one"}, Small)
	if q.Ask(private, sample()).Ticket == "" {
		t.Fatal("another account is blocked")
	}
}

func (q *Queue) HasContent(ticket string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	c := q.calls[ticket]
	return c != nil && (c.req.Messages != nil || c.req.Schema != nil || c.schema != nil || c.result.JSON != nil)
}
func (q *Queue) HasReceipt(ticket string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	c := q.calls[ticket]
	return c != nil && !c.finished.IsZero()
}

func TestReferenceIsPrivateAndPurgedOnCollection(t *testing.T) {
	q, _, _ := setup()
	m := machine("worker")
	q.Pair(alice, m, Small)
	r := sample()
	r.Reference = "private:receipt"
	ticket := q.Ask(alice, r).Ticket
	work, _ := q.Take(m)
	body, _ := json.Marshal(work)
	if strings.Contains(string(body), r.Reference) {
		t.Fatal("reference sent to worker")
	}
	if !q.Answer(m, ticket, work.Attempt, []byte(answer)) {
		t.Fatal("no answer")
	}
	if q.Collect(bob, ticket).Reference != "" {
		t.Fatal("another person's reference")
	}
	if q.Collect(alice, ticket).Reference != r.Reference {
		t.Fatal("missing reference")
	}
	if q.calls[ticket].req.Reference != "" || q.calls[ticket].result.Reference != "" {
		t.Fatal("receipt retains reference")
	}
}
