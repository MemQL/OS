//go:build live

package fleet

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/database/dbtest"
	"github.com/MemQL/OS/fleet/queue"
	"github.com/uptrace/bun/driver/pgdriver"
)

// aNode is a node of the instance with this database. Everybody is an owner on it.
func aNode(t *testing.T, dsn string, connections int) *provider {
	t.Helper()
	db := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	db.SetMaxOpenConns(connections)
	t.Cleanup(func() { _ = db.Close() })
	p := &provider{db: db, now: time.Now, people: &twoPeople{}, lists: newTurns(), resolve: func(ctx context.Context, _ queue.Actor) (queue.Access, error) {
		// The Engine takes about as many reads.
		for range 6 {
			if _, err := db.ExecContext(ctx, "SELECT pg_sleep(0.001)"); err != nil {
				return queue.Access{}, err
			}
		}
		return queue.Access{Role: "owner"}, nil
	}}
	if err := p.install(t.Context()); err != nil {
		t.Fatal("install", err)
	}
	return p
}

// withAMachine gives an account its machine, of its person p0, for everyone in it.
func withAMachine(t *testing.T, p *provider, account string) (owner queue.Actor, machine queue.Agent) {
	t.Helper()
	owner, machine = queue.Actor{Account: account, Person: "p0"}, queue.Agent{Account: account, ID: "m1"}
	if err := p.with(t.Context(), account, func(s *session) error {
		if !s.q.PairNamed(owner, machine, "studio") || !s.q.Share(owner, machine, queue.Share{Everyone: true}) {
			return denied
		}
		return nil
	}); err != nil {
		t.Fatal("a machine", err)
	}
	return owner, machine
}

// TestFleetManyWaitingLive has many more pages wait on a node than it has
// connections, and has a machine of each account renamed on another node. All of
// them hear of it and read the list again, and meanwhile the node goes on with
// everything else. Whoever has an account in a transaction needs a second
// connection to read what a person may do, so pages that took every connection to
// wait for the account would leave none for that.
func TestFleetManyWaitingLive(t *testing.T) {
	for _, c := range []struct{ connections, pages, accounts int }{{4, 20, 1}, {4, 40, 2}, {10, 40, 1}, {10, 80, 1}} {
		t.Run(fmt.Sprintf("%d connections, %d pages, %d accounts", c.connections, c.pages, c.accounts), func(t *testing.T) {
			ctx := t.Context()
			dsn := dbtest.EmptyDatabase(t, "Fleet pages that wait")
			here, there := aNode(t, dsn, c.connections), aNode(t, dsn, c.connections)
			// Each page is that of a person of its own.
			person := func(i int) queue.Actor {
				return queue.Actor{Account: fmt.Sprint("a", i%c.accounts), Person: fmt.Sprint("p", i)}
			}
			for i := range c.accounts {
				withAMachine(t, here, person(i).Account)
			}
			mark := func(i int, after string) (string, error) {
				answer, err := here.changes(ctx, person(i), map[string]any{"after": after})
				if err != nil {
					return "", err
				}
				return answer.(map[string]any)["changes"].([]map[string]string)[0]["mark"], nil
			}
			marks := make([]string, c.pages)
			for i := range marks {
				var err error
				if marks[i], err = mark(i, ""); err != nil {
					t.Fatal("the first mark", err)
				}
			}

			var pages, others sync.WaitGroup
			began := time.Now()
			for i := range marks {
				pages.Go(func() {
					after, err := mark(i, marks[i])
					if err != nil || after == marks[i] {
						t.Errorf("page %d heard of nothing: %v after %v", i, err, time.Since(began))
					}
					if _, err := here.machines(ctx, person(i), nil); err != nil {
						t.Errorf("page %d has no list: %v after %v", i, err, time.Since(began))
					}
				})
			}
			// Something that has to do with none of it goes on all the time.
			stop := make(chan struct{})
			var longest time.Duration
			others.Go(func() {
				for {
					select {
					case <-stop:
						return
					case <-time.After(10 * time.Millisecond):
					}
					asked := time.Now()
					if _, err := here.db.ExecContext(ctx, "SELECT 1"); err != nil {
						t.Error("something else", err)
					}
					longest = max(longest, time.Since(asked))
				}
			})
			time.Sleep(time.Second)
			for i := range c.accounts {
				if err := there.with(ctx, person(i).Account, func(s *session) error {
					if !s.q.Rename(queue.Actor{Account: s.account, Person: "p0"}, queue.Agent{Account: s.account, ID: "m1"}, "attic") {
						return denied
					}
					return nil
				}); err != nil {
					t.Error("the other node", err)
				}
			}
			pages.Wait()
			close(stop)
			others.Wait()
			t.Logf("all had their lists %v after they began to wait. The longest that something else waited was %v", time.Since(began), longest)
			if longest > time.Second {
				t.Errorf("something else waited %v for a connection", longest)
			}
		})
	}
}

// TestFleetAccountsWaitApartLive has one account locked on another node, with some
// of its lists in line here. Another account's list is read as if they were not
// there.
func TestFleetAccountsWaitApartLive(t *testing.T) {
	ctx := t.Context()
	dsn := dbtest.EmptyDatabase(t, "Fleet accounts apart")
	here, there := aNode(t, dsn, 4), aNode(t, dsn, 4)
	slow, _ := withAMachine(t, here, "self")
	other, _ := withAMachine(t, here, "a2")
	locked, err := there.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Rollback()
	if _, err := locked.ExecContext(ctx, "SELECT 1 FROM fleet_account WHERE account='self' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	var line sync.WaitGroup
	for range 3 {
		line.Go(func() { _, _ = here.machines(ctx, slow, nil) })
	}
	time.Sleep(200 * time.Millisecond)
	began := time.Now()
	if _, err := here.machines(ctx, other, nil); err != nil || time.Since(began) > time.Second {
		t.Errorf("another account's list took %v (%v)", time.Since(began), err)
	}
	t.Logf("another account's list took %v", time.Since(began))
	if err := locked.Rollback(); err != nil {
		t.Fatal(err)
	}
	line.Wait()
}

// TestFleetLooksAtWhatIsOpenLive has a call open, which is a change to whoever
// waits, and one that no look reads. No call stays open for an hour, so the look
// reads none that is older, and finds the others by their index.
func TestFleetLooksAtWhatIsOpenLive(t *testing.T) {
	ctx := t.Context()
	p := aNode(t, dbtest.EmptyDatabase(t, "Fleet looking for changes"), 4)
	if err := p.with(ctx, "self", func(*session) error { return nil }); err != nil {
		t.Fatal(err)
	}
	look := func() string {
		t.Helper()
		found, err := p.stored(ctx, "self")
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	call := func(ticket int, opened time.Time) {
		t.Helper()
		if _, err := p.db.ExecContext(ctx, "INSERT INTO fleet_call(account,ticket,created,collected,payload) VALUES('self',$1,$2,false,'{}')", ticket, opened); err != nil {
			t.Fatal(err)
		}
	}
	was := look()
	call(1, time.Now().Add(-2*time.Hour))
	if now := look(); now != was {
		t.Errorf("a call of two hours ago is a change: %q, then %q", was, now)
	}
	call(2, time.Now().Add(-10*time.Minute))
	open := look()
	if open == was {
		t.Error("an open call is no change")
	}
	if _, err := p.db.ExecContext(ctx, "UPDATE fleet_call SET finished=now() WHERE ticket=2"); err != nil {
		t.Fatal(err)
	}
	if now := look(); now == open {
		t.Error("the end of a call is no change")
	}
}
