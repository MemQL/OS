package queue

import (
	"context"
	"testing"
	"time"
)

func TestPollWakesAndDisconnectRequeues(t *testing.T) {
	q, _, _ := setup()
	a, b := machine("a"), machine("b")
	q.Pair(alice, a, Small)
	q.Pair(alice, b, Small)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out := make(chan Work, 1)
	go func() { w, _ := q.Poll(ctx, a); out <- w }()
	// Wait until the goroutine has entered the poll or the test times out.
	for !q.polling(a) && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if !q.polling(a) {
		t.Fatal("poll did not wait")
	}
	ticket := q.Ask(alice, sample()).Ticket
	w := <-out
	if w.Ticket != ticket || ticket == "" || w.Attempt != 1 {
		t.Fatal("poll did not wake", w.Ticket)
	}
	if !q.Bye(a) || q.Answer(a, ticket, 1, []byte(answer)) {
		t.Fatal("disconnected response")
	}
	if !q.Bye(a) {
		t.Fatal("repeated bye")
	}
	second, ok := q.Poll(ctx, b)
	if !ok || second.Ticket != ticket || second.Attempt != 2 {
		t.Fatal("not reassigned")
	}
	if !q.Bye(b) || q.Collect(alice, ticket).Refused != MachineLost {
		t.Fatal("lost retry")
	}
	if q.Ask(alice, sample()).Refused != NoMachine {
		t.Fatal("still counted online")
	}
	if !q.Ping(a) || q.Ask(alice, sample()).Ticket == "" {
		t.Fatal("machine cannot return")
	}
}

func (q *Queue) polling(a Agent) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.waiting[a] != nil
}

func TestPollCancelledOrRevoked(t *testing.T) {
	q, _, _ := setup()
	m := machine("one")
	q.Pair(alice, m, Small)
	canceled, stop := context.WithCancel(context.Background())
	stop()
	ticket := q.Ask(alice, sample()).Ticket
	if _, ok := q.Poll(canceled, m); ok {
		t.Fatal("cancelled poll took work")
	}
	if !q.Cancel(alice, ticket) {
		t.Fatal("cannot cancel")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stopped := make(chan bool, 1)
	go func() { _, ok := q.Poll(ctx, m); stopped <- ok }()
	for !q.polling(m) && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if !q.polling(m) {
		t.Fatal("poll did not wait")
	}
	if _, ok := q.Poll(ctx, m); ok || ctx.Err() != nil {
		t.Fatal("second poll not refused immediately")
	}
	if !q.Revoke(alice, m) || <-stopped || ctx.Err() != nil {
		t.Fatal("revocation did not end poll")
	}
	if q.Bye(m) {
		t.Fatal("accepted revoked agent")
	}
}

func TestPollWakesOnBye(t *testing.T) {
	q, _, _ := setup()
	m := machine("sleep")
	q.Pair(alice, m, Small)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stopped := make(chan bool, 1)
	go func() { _, ok := q.Poll(ctx, m); stopped <- ok }()
	for !q.polling(m) && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if !q.Bye(m) || <-stopped || ctx.Err() != nil {
		t.Fatal("bye did not wake old poll")
	}
	if q.Ask(alice, sample()).Refused != NoMachine {
		t.Fatal("poll resurrected disconnected machine")
	}
}
