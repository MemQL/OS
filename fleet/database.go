package fleet

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/MemQL/OS/fleet/queue"
)

var unavailable = errors.New("fleet unavailable")

// unread is unavailable where somebody's rights, account or name could not be read. A
// method that ends with it has changed nothing. With any other nobody knows: the storage
// may have kept a change and not have said so.
var unread = fmt.Errorf("%w: somebody's rights, account or name could not be read", unavailable)
var denied = errors.New("fleet request refused")

type session struct {
	account string
	tx      *sql.Tx
	q       *queue.Queue
	access  func(queue.Actor) queue.Access
	now     time.Time
	notify  bool
}

// Stored separately so one claim never copies unrelated requests into a
// new version. Only the current hour of receipts participates in quotas.
type image struct {
	Version  int                       `json:"version"`
	Primary  string                    `json:"primary"`
	Next     uint64                    `json:"next"`
	Settings map[string]queue.Settings `json:"settings"`
	Machines []json.RawMessage         `json:"machines"`
	Calls    []json.RawMessage         `json:"calls"`
}

func (p *provider) install(ctx context.Context) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(6050448601)"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, schema); err != nil {
		return err
	}
	var old bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM fleet_account WHERE revision<>1)").Scan(&old); err != nil || old {
		return unavailable
	}
	return tx.Commit()
}

// Every read, claim and write for an account uses the same gate on all
// replicas. A long poll never sleeps inside this transaction.
func (p *provider) with(ctx context.Context, account string, fn func(*session) error) error {
	if p.db == nil || account == "" {
		return unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return unavailable
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO fleet_account(account) VALUES ($1) ON CONFLICT DO NOTHING", account); err != nil {
		return unavailable
	}
	var raw string
	old := image{Primary: "self", Version: 1}
	if err = tx.QueryRowContext(ctx, "SELECT next_ticket,settings FROM fleet_account WHERE account=$1 AND revision=1 FOR UPDATE", account).Scan(&old.Next, &raw); err != nil {
		return unavailable
	}
	if json.Unmarshal([]byte(raw), &old.Settings) != nil {
		return unavailable
	}
	s := &session{account: account, tx: tx, now: p.now().UTC()}
	var failed bool
	access := map[queue.Actor]queue.Access{}
	s.access = func(a queue.Actor) queue.Access {
		if a.Account != account || a.System || a.Person == "" {
			return queue.Access{}
		}
		if v, ok := access[a]; ok {
			return v
		}
		v, e := p.resolve(ctx, a)
		if e != nil {
			failed = true
		}
		access[a] = v
		return v
	}
	if err = s.load(ctx, &old); err != nil {
		return unavailable
	}
	data, err := json.Marshal(old)
	if err != nil {
		return unavailable
	}
	s.q, err = queue.Restore(data, "self", func() time.Time { return s.now }, s.access)
	if err != nil {
		return unavailable
	}
	s.q.Sweep()
	err = fn(s)
	// A right that could not be read is not one that is missing, and fn may have
	// refused for it.
	if failed {
		return unread
	}
	if err != nil {
		return err
	}
	data, err = s.q.Snapshot()
	if failed {
		return unread
	}
	if err != nil {
		return unavailable
	}
	var current image
	if json.Unmarshal(data, &current) != nil {
		return unavailable
	}
	if err = s.save(ctx, old, current); err != nil {
		return unavailable
	}
	if s.notify {
		if _, err = tx.ExecContext(ctx, "SELECT pg_notify('fleet_ready','')"); err != nil {
			return unavailable
		}
	}
	if tx.Commit() != nil {
		return unavailable
	}
	return nil
}

// found is what a lookup that ended in err comes to. What is not there is
// refused. When the storage did not answer, nobody knows.
func found(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sql.ErrNoRows):
		return denied
	}
	return unavailable
}
func (s *session) load(ctx context.Context, img *image) error {
	rows, err := s.tx.QueryContext(ctx, `SELECT m.payload,p.seen FROM fleet_machine m LEFT JOIN fleet_presence p USING(account,id) WHERE m.account=$1 ORDER BY m.id`, s.account)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		var seen sql.NullTime
		if err = rows.Scan(&b, &seen); err != nil {
			return err
		}
		raw, err := presence(b, seen.Time.UTC())
		if err != nil {
			return err
		}
		img.Machines = append(img.Machines, raw)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	calls, err := s.tx.QueryContext(ctx, `SELECT payload FROM fleet_call WHERE account=$1 AND (NOT collected OR created >= $2) ORDER BY ticket`, s.account, s.now.Add(-time.Hour))
	if err != nil {
		return err
	}
	defer calls.Close()
	for calls.Next() {
		var b []byte
		if err = calls.Scan(&b); err != nil {
			return err
		}
		img.Calls = append(img.Calls, b)
	}
	return calls.Err()
}
func presence(b []byte, at time.Time) ([]byte, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(b, &fields) != nil || fields == nil {
		return nil, unavailable
	}
	fields["seen"], _ = json.Marshal(at)
	return json.Marshal(fields)
}

type machineIndex struct {
	Agent queue.Agent
	Seen  time.Time
	Owner queue.Actor
}
type callIndex struct {
	Ticket            string
	Actor             queue.Actor
	Created, Finished time.Time
	Collected         bool
}

func (s *session) save(ctx context.Context, old, cur image) error {
	before, _ := json.Marshal(old.Settings)
	after, _ := json.Marshal(cur.Settings)
	if old.Next != cur.Next || !bytes.Equal(before, after) {
		if _, err := s.tx.ExecContext(ctx, "UPDATE fleet_account SET next_ticket=$2,settings=$3 WHERE account=$1", s.account, cur.Next, string(after)); err != nil {
			return err
		}
	}
	prev := map[string][]byte{}
	for _, row := range old.Machines {
		var m machineIndex
		if json.Unmarshal(row, &m) != nil {
			return unavailable
		}
		prev[m.Agent.ID] = row
	}
	for _, row := range cur.Machines {
		var m, prior machineIndex
		if json.Unmarshal(row, &m) != nil || m.Agent.Account != s.account || m.Owner.Account != s.account {
			return unavailable
		}
		id := m.Agent.ID
		was := prev[id]
		_ = json.Unmarshal(was, &prior)
		a, _ := presence(was, time.Time{})
		b, err := presence(row, time.Time{})
		if err != nil {
			return err
		}
		if !bytes.Equal(a, b) {
			if _, err = s.tx.ExecContext(ctx, `INSERT INTO fleet_machine(account,id,payload) VALUES ($1,$2,$3) ON CONFLICT(account,id) DO UPDATE SET payload=excluded.payload`, s.account, id, string(b)); err != nil {
				return err
			}
		}
		if m.Seen.IsZero() && !prior.Seen.IsZero() {
			_, err = s.tx.ExecContext(ctx, "DELETE FROM fleet_presence WHERE account=$1 AND id=$2", s.account, id)
		} else if !m.Seen.IsZero() && (prior.Seen.IsZero() || m.Seen.Sub(prior.Seen) >= time.Minute) {
			_, err = s.tx.ExecContext(ctx, `INSERT INTO fleet_presence(account,id,seen) VALUES($1,$2,$3) ON CONFLICT(account,id) DO UPDATE SET seen=excluded.seen`, s.account, id, m.Seen)
		}
		if err != nil {
			return err
		}
	}
	prev = map[string][]byte{}
	for _, row := range old.Calls {
		var c callIndex
		if json.Unmarshal(row, &c) != nil {
			return unavailable
		}
		prev[c.Ticket] = row
	}
	for _, row := range cur.Calls {
		var c callIndex
		if json.Unmarshal(row, &c) != nil || c.Actor.Account != s.account {
			return unavailable
		}
		if !bytes.Equal(prev[c.Ticket], row) {
			var end any
			if !c.Finished.IsZero() {
				end = c.Finished
			}
			if _, err := s.tx.ExecContext(ctx, `INSERT INTO fleet_call(account,ticket,created,finished,collected,payload) VALUES($1,$2,$3,$4,$5,$6)
 ON CONFLICT(account,ticket) DO UPDATE SET payload=excluded.payload,finished=excluded.finished,collected=excluded.collected`, s.account, c.Ticket, c.Created, end, c.Collected, string(row)); err != nil {
				return err
			}
		}
		delete(prev, c.Ticket)
	}
	for id := range prev {
		if _, err := s.tx.ExecContext(ctx, "DELETE FROM fleet_call WHERE account=$1 AND ticket=$2", s.account, id); err != nil {
			return err
		}
	}
	return nil
}
