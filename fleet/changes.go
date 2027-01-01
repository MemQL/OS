package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/MemQL/OS/fleet/queue"
)

// How long fleetChanges waits for a change, how often it looks for one, and how
// many times at once a person can wait on a node: for a page on each of their
// devices, and one or two that they closed and nobody has told the node of.
const (
	waitForChange = 25 * time.Second
	lookEvery     = 2 * time.Second
	waitsAtOnce   = 5
)

// changes answers once the caller's list of machines is no longer the one that
// after marks, and at the latest when the time is up. It holds nothing while it
// waits: no transaction, no lock and no connection.
//
// Between two lists it only asks whether anything that is stored has changed,
// which takes no lock. What changes without that, such as a right of somebody's
// or the time since a machine was in touch, is in the list it reads at the end.
//
// Whoever waits too many times already gets the mark they sent, at once and before
// anything is read. A page that gets the mark it had, and gets it early, is told by
// that to read the list now and then.
func (p *provider) changes(ctx context.Context, a queue.Actor, args map[string]any) (any, error) {
	after := text(args, "after")
	// One row, with an id, because an assistant is given rows by their ids.
	answer := func(mark string) any {
		return map[string]any{"changes": []map[string]string{{"id": "machines", "mark": mark}}}
	}
	// Without a mark there is nothing to wait for.
	if after != "" {
		release, ok := p.waiting.hold(a.Person)
		if !ok {
			return answer(after), nil
		}
		defer release()
	}
	end := time.NewTimer(waitForChange)
	defer end.Stop()
	look := time.NewTicker(lookEvery)
	defer look.Stop()
	for last := false; ; {
		// Before the list, so that nothing which changes in between is missed.
		before, err := p.stored(ctx, a.Account)
		if err != nil {
			return nil, err
		}
		mark, err := p.mark(ctx, a)
		if err != nil {
			return nil, err
		}
		if mark != after || last {
			return answer(mark), nil
		}
		for now := before; now == before && !last; {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-end.C:
				last = true
			case <-look.C:
				if now, err = p.stored(ctx, a.Account); err != nil {
					return nil, err
				}
			}
		}
	}
}

// mark is a digest of the list that the caller has now. When a machine was last
// in touch is not in it, or every machine at rest would be a change.
func (p *provider) mark(ctx context.Context, a queue.Actor) (string, error) {
	type entry struct {
		queue.MachineInfo
		Uses *usesRow `json:"uses,omitempty"`
	}
	var list []entry
	if err := p.list(ctx, a, func(s *session) error {
		able, err := s.abilities(ctx)
		if err != nil {
			return err
		}
		for _, m := range s.q.Machines(a) {
			report, said := able[m.Agent.ID]
			m.Seen, m.State = time.Time{}, stands(m, report.Ability, said)
			var details *usesRow
			if m.Whole && said {
				details = uses(report.Ability, m.State == "offline")
				details.Cockpit = report.Cockpit
			}
			list = append(list, entry{m, details})
		}
		return nil
	}); err != nil {
		return "", err
	}
	held, err := json.Marshal(list)
	if err != nil {
		return "", err
	}
	return digest(string(held))[:32], nil
}

// list is open for whoever reads their list of machines, in their account's turn.
func (p *provider) list(ctx context.Context, a queue.Actor, fn func(*session) error) error {
	leave, err := p.lists.take(ctx, a.Account)
	if err != nil {
		return err
	}
	defer leave()
	return p.open(ctx, a, queue.Read, fn)
}

// listsAtOnce is how many lists of machines a node reads at the same time. Each
// takes two connections at most, and a small pool has four.
const listsAtOnce = 2

// turns are those of the lists of machines on this node. Everybody who waits for a
// change reads theirs in the same moment. Each read keeps a connection while it
// waits for the account, and whoever has the account needs another one to read what
// a person may do. If the reads had them all, nobody would get on, and nothing else
// that needs one either.
//
// So an account's lists are read one after the other, which its lock would have
// them do anyway, and those of few accounts at once. Nobody who waits here has a
// connection. An account that is slow has one place, and the others have the rest.
type turns struct {
	sync.Mutex
	of     map[string]*turn // by account, as long as somebody reads or waits
	places chan struct{}
}

// turn is one account's, and how many read or wait for it.
type turn struct {
	taken chan struct{}
	here  int
}

func newTurns() *turns {
	return &turns{of: map[string]*turn{}, places: make(chan struct{}, listsAtOnce)}
}

// take waits for the account's turn and then for a place on the node. Whoever goes
// before that keeps neither. leave gives both back.
func (t *turns) take(ctx context.Context, account string) (leave func(), err error) {
	t.Lock()
	own := t.of[account]
	if own == nil {
		own = &turn{taken: make(chan struct{}, 1)}
		t.of[account] = own
	}
	own.here++
	t.Unlock()
	gone := func() {
		t.Lock()
		defer t.Unlock()
		if own.here--; own.here == 0 {
			delete(t.of, account)
		}
	}
	select {
	case own.taken <- struct{}{}:
	case <-ctx.Done():
		gone()
		return nil, ctx.Err()
	}
	select {
	case t.places <- struct{}{}:
	case <-ctx.Done():
		<-own.taken
		gone()
		return nil, ctx.Err()
	}
	return func() {
		<-t.places
		<-own.taken
		gone()
	}, nil
}

// waits counts how many times each person waits on this node.
type waits struct {
	sync.Mutex
	of map[string]int
}

// hold takes one of a person's places, if there is one. release gives it back.
func (w *waits) hold(person string) (release func(), ok bool) {
	w.Lock()
	defer w.Unlock()
	if w.of[person] >= waitsAtOnce {
		return nil, false
	}
	if w.of == nil {
		w.of = map[string]int{}
	}
	w.of[person]++
	return func() {
		w.Lock()
		defer w.Unlock()
		if w.of[person]--; w.of[person] == 0 {
			delete(w.of, person)
		}
	}, true
}

// stored changes when a machine of the account, its being in touch, an open call
// or a setting is written. Every write gives its row a new xmin. The prompts in
// the calls are not read. No call is open for more than ten minutes. The hour
// spares each look the receipts of a month, which are not indexed by their end.
func (p *provider) stored(ctx context.Context, account string) (string, error) {
	var rows string
	err := p.db.QueryRowContext(ctx, `SELECT concat_ws('|',
 (SELECT xmin::text FROM fleet_account WHERE account=$1),
 (SELECT xmin::text FROM fleet_cockpit),
 (SELECT string_agg(concat(id,' ',xmin),',' ORDER BY id) FROM fleet_ability WHERE account=$1),
 (SELECT string_agg(concat(m.id,' ',m.xmin,' ',p.seen IS NULL),',' ORDER BY m.id) FROM fleet_machine m LEFT JOIN fleet_presence p USING(account,id) WHERE m.account=$1),
 (SELECT string_agg(concat(ticket,' ',xmin),',' ORDER BY ticket) FROM fleet_call WHERE account=$1 AND created>=$2 AND finished IS NULL))`, account, p.now().Add(-time.Hour)).Scan(&rows)
	if err != nil {
		return "", fmt.Errorf("%w: looking for changes: %w", unavailable, err)
	}
	return rows, nil
}
