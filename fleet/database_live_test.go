//go:build live

package fleet

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/OS/discovery/offeredtest"
	"github.com/MemQL/OS/fleet/queue"
	"github.com/uptrace/bun/driver/pgdriver"
)

// TestFleetDatabaseLive uses independent connection pools. No process-local
// queue or lock can make the second node see what the first committed.
func TestFleetDatabaseLive(t *testing.T) {
	ctx := t.Context()
	dsn := dbtest.EmptyDatabase(t, "Fleet queue storage")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	open := func() *provider {
		t.Helper()
		db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
		t.Cleanup(func() { _ = db.Close() })
		p := &provider{db: db, now: func() time.Time { return now }, resolve: func(_ context.Context, a queue.Actor) (queue.Access, error) {
			if a.Person == "member" {
				return queue.Access{Role: "owner"}, nil
			}
			return queue.Access{}, nil
		}}
		if err := p.install(ctx); err != nil {
			t.Fatal("install", err)
		}
		return p
	}
	run := func(p *provider, account string, fn func(*queue.Queue)) {
		t.Helper()
		if err := p.with(ctx, account, func(s *session) error { fn(s.q); return nil }); err != nil {
			t.Fatal("transaction", err)
		}
	}
	owner := func(account string) queue.Actor { return queue.Actor{Account: account, Person: "member"} }
	agent := func(account, id string) queue.Agent { return queue.Agent{Account: account, ID: id} }
	req := func(account string) queue.Request {
		return queue.Request{Purpose: "test.preview", Reference: "private-handle-" + account, Size: queue.Small,
			Messages: []queue.Message{{Role: "user", Text: "private-input-" + account}},
			Schema:   json.RawMessage(`{"type":"object","additionalProperties":false,"required":["edit"],"properties":{"edit":{"type":"string"}}}`)}
	}
	answer := []byte(`{"edit":"private-result"}`)
	p := open()
	// Account-local identifiers intentionally collide in both tables.
	for _, account := range []string{"self", "other"} {
		run(p, account, func(q *queue.Queue) {
			s := queue.DefaultSettings()
			s.Models[queue.Small] = []string{"local:4b"}
			if !q.Configure(owner(account), s) {
				t.Fatal("configure")
			}
			for _, name := range []string{"one", "two"} {
				m := agent(account, name)
				if !q.PairNamed(owner(account), m, name) || !q.Offer(m, name, []queue.Offer{{Name: "local:4b", Tested: true, Context: 8192}}) {
					t.Fatal("fixture")
				}
			}
			if got := q.Ask(owner(account), req(account)); got.Ticket != "1" {
				t.Fatal("first ticket", got.Refused)
			}
		})
	}
	replica := open() // Reinstall against populated rows.
	run(replica, "self", func(q *queue.Queue) {
		if len(q.Machines(owner("self"))) != 2 || len(q.Machines(owner("other"))) != 0 {
			t.Fatal("machine scope lost after install")
		}
		if got := q.Collect(owner("other"), "1"); got.Refused != queue.NotAllowed {
			t.Fatal("foreign collection")
		}
		if _, ok := q.Take(agent("other", "one")); ok {
			t.Fatal("foreign claim")
		}
	})
	type claim struct {
		id  queue.Agent
		job queue.Work
		ok  bool
		err error
	}
	start := make(chan struct{})
	claims := make(chan claim, 2)
	for name, node := range map[string]*provider{"one": p, "two": replica} {
		go func() {
			<-start
			c := claim{id: agent("self", name)}
			c.err = node.with(ctx, "self", func(s *session) error { c.job, c.ok = s.q.Take(c.id); return nil })
			claims <- c
		}()
	}
	close(start)
	winner, loser := <-claims, <-claims
	if !winner.ok {
		winner, loser = loser, winner
	}
	if winner.err != nil || loser.err != nil || !winner.ok || loser.ok {
		t.Fatal("expected one committed claim", winner.err, loser.err)
	}
	job := winner.job
	if job.Ticket != "1" || job.Attempt != 1 || job.Model != "local:4b" || len(job.Messages) != 1 || job.Messages[0].Text != "private-input-self" {
		t.Fatal("wrong assignment")
	}
	usage := queue.Usage{Model: job.Model, Seconds: 1.5, TokensIn: 15, TokensOut: 5}
	run(replica, "self", func(q *queue.Queue) {
		if q.AnswerWith(loser.id, "1", 1, answer, "", usage) || !q.AnswerWith(winner.id, "1", 1, answer, "", usage) {
			t.Fatal("assignment lost")
		}
	})
	run(p, "other", func(q *queue.Queue) {
		if got := q.Collect(owner("other"), "1"); !got.Waiting {
			t.Fatal("answer crossed accounts")
		}
		w, ok := q.Take(agent("other", "one"))
		if !ok || len(w.Messages) != 1 || w.Messages[0].Text != "private-input-other" {
			t.Fatal("unrelated row changed")
		}
		if !q.AnswerWith(agent("other", "one"), "1", 1, answer, "", usage) {
			t.Fatal("second account answer")
		}
	})

	// Mutate both queue and SQL inside a callback which aborts. Neither the
	// delivery nor the direct update may escape the transaction.
	abort := errors.New("rollback test")
	err := p.with(ctx, "self", func(s *session) error {
		if got := s.q.Collect(owner("self"), "1"); !bytes.Equal(got.JSON, answer) {
			t.Fatal("missing answer before rollback")
		}
		if _, err := s.tx.ExecContext(ctx, "UPDATE fleet_account SET next_ticket=70 WHERE account=$1", "self"); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal("rollback", err)
	}
	check := func(account string, collected bool) {
		t.Helper()
		var payload []byte
		var flag bool
		if err := p.db.QueryRowContext(ctx, "SELECT payload,collected FROM fleet_call WHERE account=$1 AND ticket=1", account).Scan(&payload, &flag); err != nil {
			t.Fatal("stored call", err)
		}
		var c queue.StoredCall
		if json.Unmarshal(payload, &c) != nil || c.Actor != owner(account) || c.Collected != collected || flag != collected {
			t.Fatal("receipt state")
		}
		if c.Request.Messages != nil || c.Request.Reference != "" || c.Schema != nil || c.Result.Usage != usage || c.Finished.IsZero() {
			t.Fatal("unexpected persisted request or receipt")
		}
		if collected {
			if c.Answer != nil || c.Result.Reference != "" || bytes.Contains(payload, []byte("private-")) {
				t.Fatal("content survived collection")
			}
		} else if !bytes.Equal(c.Answer, answer) || c.Result.Reference != req(account).Reference {
			t.Fatal("missing pending answer")
		}
	}
	check("self", false)
	if err := replica.install(ctx); err != nil {
		t.Fatal("repeat install", err)
	}
	run(replica, "self", func(q *queue.Queue) {
		got := q.Collect(owner("self"), "1")
		if !bytes.Equal(got.JSON, answer) || got.Usage != usage || got.Machine != winner.id {
			t.Fatal("rollback lost reply")
		}
	})
	run(p, "self", func(q *queue.Queue) {
		if q.Collect(owner("self"), "1").Refused != queue.NotAllowed {
			t.Fatal("reply collected twice")
		}
		if got := q.Ask(owner("self"), req("self")); got.Ticket != "2" || !q.Cancel(owner("self"), got.Ticket) {
			t.Fatal("rolled-back counter leaked")
		}
	})
	check("self", true)
	check("other", false)
	// The second account never collects. An ordinary transaction omits old
	// collected receipts, so maintenance must remove historical rows itself.
	now = now.Add(time.Hour + time.Second)
	// It takes the time of the last contact of every machine that is offline by
	// then, too. An assistant is told so.
	lastContact := func(kept bool) {
		t.Helper()
		run(p, "self", func(q *queue.Queue) {
			for _, m := range q.Machines(owner("self")) {
				if m.Online || m.Seen.IsZero() == kept {
					t.Fatal("offline machine", m.Agent.ID, m.Online, m.Seen)
				}
			}
		})
	}
	lastContact(true)
	if err := replica.maintain(ctx); err != nil {
		t.Fatal("clear expired content", err)
	}
	lastContact(false)
	offeredtest.Says(t, "fleetMachines.list", "seen", "null soon after online turns false")
	check("self", true)
	check("other", true)
	now = now.Add(29 * 24 * time.Hour)
	if err := p.maintain(ctx); err != nil {
		t.Fatal("retain receipts", err)
	}
	check("self", true)
	check("other", true)
	now = now.Add(24 * time.Hour)
	if err := replica.maintain(ctx); err != nil {
		t.Fatal("expire receipts", err)
	}
	var n int
	if err := p.db.QueryRowContext(ctx, "SELECT count(*) FROM fleet_call").Scan(&n); err != nil || n != 0 {
		t.Fatal("late historical rows", n, err)
	}
	run(p, "self", func(q *queue.Queue) {
		if !q.Ping(winner.id) || q.Ask(owner("self"), req("self")).Ticket != "3" {
			t.Fatal("cleanup reset durable high water mark")
		}
	})
}
