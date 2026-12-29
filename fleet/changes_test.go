package fleet

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery/discoverytest"
	"github.com/MemQL/OS/discovery/offeredtest"
	"github.com/MemQL/OS/fleet/queue"
)

// after has something written to the storage once that time has gone by. It
// happens at the next look, for which nothing else is needed at the same time.
func after(store *oneMachine, wait time.Duration, version string, does func()) {
	began := time.Now()
	store.look = func() {
		if time.Since(began) < wait {
			return
		}
		store.look = nil
		does()
		store.reads = map[string]any{"SELECT concat_ws(": []driver.Value{version}}
	}
}

func wait(t *testing.T, p *provider, ctx context.Context, from string) (mark string, took time.Duration, err error) {
	t.Helper()
	began := time.Now()
	args := map[string]any{}
	if from != "" {
		args["after"] = from
	}
	rows, err := p.run(ctx, "changes", args)
	took = time.Since(began)
	if err != nil {
		return "", took, err
	}
	var answer map[string][]map[string]string
	if err := json.Unmarshal(rows[0].Payload, &answer); err != nil || len(answer["changes"]) != 1 || answer["changes"][0]["mark"] == "" {
		t.Fatalf("the answer is %s, %v", rows[0].Payload, err)
	}
	return answer["changes"][0]["mark"], took, nil
}

// Somebody who has the list as it is waits until it changes, and 25 seconds at
// most. Meanwhile they hold no connection to the database, and so no lock.
func TestWaitingForAChange(t *testing.T) { discoverytest.BothWays(t, testWaitingForAChange) }

func testWaitingForAChange(t *testing.T) {
	p, store := withOneMachine(t)
	synctest.Test(t, func(t *testing.T) {
		mark, took, err := wait(t, p, ownersCall(nil), "")
		if err != nil || took != 0 {
			t.Fatalf("the first mark: %v after %v", err, took)
		}
		if _, took, err := wait(t, p, ownersCall(nil), "another"); err != nil || took != 0 {
			t.Errorf("with an old mark: %v after %v", err, took)
		}
		store.opened = 0
		again, took, err := wait(t, p, ownersCall(nil), mark)
		if err != nil || again != mark || took != 25*time.Second || store.opened != 2 {
			t.Errorf("with nothing changed: %q %v after %v and %d transactions, want %q", again, err, took, store.opened, mark)
		}

		// The machine gets another name after five seconds.
		after(store, 5*time.Second, "renamed", func() { rename(t, store, "attic") })
		held := make(chan int, 1)
		go func() { time.Sleep(3 * time.Second); held <- p.db.(*sql.DB).Stats().InUse }()
		renamed, took, err := wait(t, p, ownersCall(nil), mark)
		if err != nil || renamed == mark || took != 6*time.Second {
			t.Errorf("with a new name: %q %v after %v", renamed, err, took)
		}
		if n := <-held; n != 0 {
			t.Errorf("%d connections in use while it waited", n)
		}

		// A write that leaves the person's list as it was is no change to them.
		after(store, 3*time.Second, "somebody else's call", func() {})
		if again, took, err := wait(t, p, ownersCall(nil), renamed); err != nil || again != renamed || took != 25*time.Second {
			t.Errorf("with a change that is not theirs: %q %v after %v", again, err, took)
		}
	})
}

// When the time is up the list is read once more, because a right that was lost,
// or the time itself, leaves nothing in Fleet's storage.
func TestWaitingEndsWithTheListAsItIs(t *testing.T) {
	discoverytest.BothWays(t, testWaitingEndsWithTheListAsItIs)
}

func testWaitingEndsWithTheListAsItIs(t *testing.T) {
	p, _ := withOneMachine(t)
	synctest.Test(t, func(t *testing.T) {
		mark, _, err := wait(t, p, ownersCall(nil), "")
		if err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		p.now = func() time.Time {
			return readAt.Add(10 * time.Minute * time.Duration(time.Since(began)/(25*time.Second)))
		}
		if after, took, err := wait(t, p, ownersCall(nil), mark); err != nil || after == mark || took != 25*time.Second {
			t.Errorf("the machine was quiet for ten minutes: %q %v after %v", after, err, took)
		}
	})
}

// Whoever leaves ends their waiting at once. Whoever may not see the fleet, or
// loses that right while they wait, is refused.
func TestWaitingIsForWhoeverIsThere(t *testing.T) {
	discoverytest.BothWays(t, testWaitingIsForWhoeverIsThere)
}

func testWaitingIsForWhoeverIsThere(t *testing.T) {
	p, store := withOneMachine(t)
	synctest.Test(t, func(t *testing.T) {
		mark, _, err := wait(t, p, ownersCall(nil), "")
		if err != nil {
			t.Fatal(err)
		}
		ctx, leave := context.WithCancel(ownersCall(nil))
		go func() { time.Sleep(3 * time.Second); leave() }()
		if _, took, err := wait(t, p, ctx, mark); err == nil || took != 3*time.Second {
			t.Errorf("they left: %v after %v", err, took)
		}
		store.reads = map[string]any{"SELECT concat_ws(": errors.New("no answer in time")}
		if _, _, err := wait(t, p, ownersCall(nil), mark); !errors.Is(err, unavailable) {
			t.Errorf("with the storage silent: %v", err)
		}
		store.reads = nil
		began := time.Now()
		p.resolve = func(context.Context, queue.Actor) (queue.Access, error) {
			if time.Since(began) > time.Second {
				return queue.Access{Role: "viewer"}, nil
			}
			return queue.Access{Role: "owner"}, nil
		}
		if _, _, err := wait(t, p, ownersCall(nil), mark); !errors.Is(err, memql.ErrCapabilityNotHeld) {
			t.Errorf("the right was lost meanwhile: %v", err)
		}
	})
}

// A mark is new with everything in the list but the time of the last contact,
// and tells nothing of what it stands for.
func TestWhatIsInAMark(t *testing.T) { discoverytest.BothWays(t, testWhatIsInAMark) }

func testWhatIsInAMark(t *testing.T) {
	p, store := withOneMachine(t)
	of := func(ctx context.Context) string {
		t.Helper()
		mark, _, err := wait(t, p, ctx, "")
		if err != nil || len(mark) != 32 || strings.Trim(mark, "0123456789abcdef") != "" {
			t.Fatalf("the mark is %q, %v", mark, err)
		}
		return mark
	}
	first, was := of(ownersCall(nil)), store.stored
	p.now = func() time.Time { return readAt.Add(30 * time.Second) }
	if of(ownersCall(nil)) != first {
		t.Error("half a minute is a change")
	}
	store.quiet = 40 * time.Second
	if of(ownersCall(nil)) != first {
		t.Error("another time of the last contact is a change")
	}
	marks := map[string]string{first: "at first"}
	for what, does := range map[string]func(*queue.StoredMachine){
		"another name":   func(m *queue.StoredMachine) { m.Name = "attic" },
		"another person": func(m *queue.StoredMachine) { m.Share.People = append(m.Share.People, "u3") },
		"a pause":        func(m *queue.StoredMachine) { m.Paused = true },
		"another model":  func(m *queue.StoredMachine) { m.Models[0].Name = "other-model" },
		"its removal":    func(m *queue.StoredMachine) { m.Revoked = true },
	} {
		var machine queue.StoredMachine
		if err := json.Unmarshal(was, &machine); err != nil {
			t.Fatal(err)
		}
		does(&machine)
		store.stored, _ = json.Marshal(machine)
		mark := of(ownersCall(nil))
		if other := marks[mark]; other != "" {
			t.Errorf("%s has the mark of the machine with %s", what, other)
		}
		marks[mark] = what
	}
}

// A person has so many waits at a time on a node, and nobody else's count. One
// more is answered at once with the list as it is, which tells a page that asked
// with this very mark to read the list now and then instead.
func TestAPersonWaitsSoManyTimesAtOnce(t *testing.T) {
	discoverytest.BothWays(t, testAPersonWaitsSoManyTimesAtOnce)
}

func testAPersonWaitsSoManyTimesAtOnce(t *testing.T) {
	p, store := withOneMachine(t)
	synctest.Test(t, func(t *testing.T) {
		ana, ben := ownersCall(nil), callOf("v1:identity:user:u3", nil)
		mark, _, err := wait(t, p, ana, "")
		if err != nil {
			t.Fatal(err)
		}
		bens, _, err := wait(t, p, ben, "")
		if err != nil {
			t.Fatal(err)
		}
		// One after the other, because the storage here has one hand.
		took := make([]time.Duration, 7)
		var all sync.WaitGroup
		for i := range took {
			all.Go(func() {
				time.Sleep(time.Duration(i) * time.Millisecond)
				ctx, from := ana, mark
				if i == 6 {
					ctx, from = ben, bens
				}
				again, t0, err := wait(t, p, ctx, from)
				if took[i] = t0; err != nil || again != from {
					t.Errorf("wait %d: %q %v, want %q", i, again, err, from)
				}
			})
		}
		all.Wait()
		const whole = 25 * time.Second
		if want := []time.Duration{whole, whole, whole, whole, whole, 0, whole}; !slices.Equal(took, want) {
			t.Errorf("five waits, one more and somebody else's took %v, want %v", took, want)
		}
		// Whoever has waited, or left, gives the place back.
		for range waitsAtOnce {
			ctx, leave := context.WithTimeout(ana, time.Second)
			if _, _, err := wait(t, p, ctx, mark); err == nil {
				t.Error("somebody who left has an answer")
			}
			leave()
		}
		after(store, 3*time.Second, "renamed", func() { rename(t, store, "attic") })
		if again, took, err := wait(t, p, ana, mark); err != nil || again == mark || took != 4*time.Second {
			t.Errorf("after all of them: %q %v after %v", again, err, took)
		}
	})
	offeredtest.Says(t, "fleetChanges.wait", "mark", "the same one at once")
}

// A person can make far more calls at once than wait. Those over the limit read
// nothing, so that they hold up nobody's list.
func TestAWaitTooManyReadsNothing(t *testing.T) {
	discoverytest.BothWays(t, testAWaitTooManyReadsNothing)
}

func testAWaitTooManyReadsNothing(t *testing.T) {
	p, store := withOneMachine(t)
	synctest.Test(t, func(t *testing.T) {
		mark, _, err := wait(t, p, ownersCall(nil), "")
		if err != nil {
			t.Fatal(err)
		}
		store.opened, store.looks = 0, 0
		// They all leave after a second, so that nobody has the storage at the end.
		ctx, leave := context.WithTimeout(ownersCall(nil), time.Second)
		defer leave()
		waited := make([]bool, 60)
		var all sync.WaitGroup
		for i := range waited {
			// One after the other, because the storage here has one hand.
			all.Go(func() {
				time.Sleep(time.Duration(i) * time.Millisecond)
				again, took, err := wait(t, p, ctx, mark)
				if waited[i] = took > 0; waited[i] == (err == nil) || err == nil && again != mark {
					t.Errorf("call %d: %q %v after %v", i, again, err, took)
				}
			})
		}
		all.Wait()
		waiting := 0
		for _, one := range waited {
			if one {
				waiting++
			}
		}
		if waiting != waitsAtOnce || store.opened != waitsAtOnce || store.looks != waitsAtOnce {
			t.Errorf("of 60 calls at once %d waited, the list was read %d times and changes looked for %d times, want %d of each", waiting, store.opened, store.looks, waitsAtOnce)
		}
	})
}

// The lists of an account are read one at a time on a node. Whoever leaves gives
// up their turn, and has touched nothing.
func TestAListIsReadInTurn(t *testing.T) { discoverytest.BothWays(t, testAListIsReadInTurn) }

func testAListIsReadInTurn(t *testing.T) {
	p, store := withOneMachine(t)
	synctest.Test(t, func(t *testing.T) {
		p.lists = newTurns()
		for _, method := range []string{"changes", "machines"} {
			store.opened = 0
			theirs, err := p.lists.take(t.Context(), "self") // somebody else's
			if err != nil {
				t.Fatal(err)
			}
			ctx, leave := context.WithTimeout(ownersCall(nil), 3*time.Second)
			began := time.Now()
			if _, err := p.run(ctx, method, nil); err == nil || time.Since(began) != 3*time.Second || store.opened != 0 {
				t.Errorf("%s, left while somebody else read: %v after %v, with %d transactions", method, err, time.Since(began), store.opened)
			}
			leave()
			go func() { time.Sleep(time.Second); theirs() }()
			began = time.Now()
			if _, err := p.run(ownersCall(nil), method, nil); err != nil || time.Since(began) != time.Second || store.opened != 1 {
				t.Errorf("%s, once it was its turn: %v after %v, with %d transactions", method, err, time.Since(began), store.opened)
			}
			if len(p.lists.of) != 0 || len(p.lists.places) != 0 {
				t.Errorf("%s kept a turn: %d accounts, %d places", method, len(p.lists.of), len(p.lists.places))
			}
		}
	})
}

// An account that is slow holds up its own lists. On a node two accounts are read
// at once, and nothing is kept of one that nobody reads.
func TestAnAccountHoldsUpItsOwnListsAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		all := newTurns()
		take := func(account string, within time.Duration) (leave func(), took time.Duration) {
			ctx, stop := context.WithTimeout(t.Context(), within)
			defer stop()
			began := time.Now()
			leave, err := all.take(ctx, account)
			if took = time.Since(began); (err == nil) != (leave != nil) {
				t.Fatal(account, err)
			}
			return leave, took
		}
		slow, took := take("self", time.Second)
		if slow == nil || took != 0 {
			t.Fatal("the first list waited", took)
		}
		var line sync.WaitGroup
		for range 3 {
			line.Go(func() {
				if leave, _ := take("self", time.Minute); leave != nil {
					t.Error("two lists of an account at once")
					leave()
				}
			})
		}
		synctest.Wait()
		other, took := take("a2", time.Second)
		if other == nil || took != 0 {
			t.Fatal("another account's list waited", took)
		}
		// Whoever leaves while they wait for a place lets go of their account, for
		// whoever is behind them.
		behind := make(chan bool, 1)
		go func() {
			time.Sleep(time.Millisecond)
			leave, _ := take("a3", 10*time.Second)
			if behind <- leave != nil; leave != nil {
				leave()
			}
		}()
		if third, took := take("a3", time.Second); third != nil || took != time.Second {
			t.Error("a third account at once, after", took)
		}
		if len(all.of) != 3 {
			t.Errorf("%d accounts are kept, two are read and one waits", len(all.of))
		}
		other()
		if !<-behind {
			t.Error("the place that is free was given to nobody")
		}
		line.Wait()
		slow()
		if len(all.of) != 0 || len(all.places) != 0 {
			t.Errorf("%d accounts and %d places are kept, and nobody reads", len(all.of), len(all.places))
		}
	})
}
