package fleet

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/fleet/queue"
)

// expect.go -- "Add machine" is pressed, for a person who is about to add one. A
// machine that asked before is nobody's, even when somebody touches for it. So a
// link that a stranger sends does nothing while no machine is expected.
//
// THE PRESS DOES NOT SHOW THAT THE PERSON WANTS ONE. An assistant can press for
// them, and can be misled by a text that it reads. It would then hand them a
// stranger's link. That is why the page asks for the number that the machine
// shows: whoever has no machine in front of them has nothing to type.

// expectedFor is how long a press of "Add machine" is good for.
const expectedFor = 30 * time.Minute

// needs is what a machine has to have, in the words a person reads.
var needs = []string{"Apple Silicon", "macOS 13 or later", "16 GB of memory", "Ollama"}

// expect opens the time in which one machine can join the person's fleet in this
// account, under this name if there is one. Pressing again starts it anew, with
// the new name or none, and pressing in another account moves it there: a touch
// names no account, so there is never more than one to choose.
//
// A press counts for a machine that asks after it (joined). So pressing again
// while the first press is still open here keeps when that one was, or a Mac that
// asks already would have to begin again.
func (s *session) expect(ctx context.Context, a queue.Actor, name string) error {
	if name != "" && !queue.ValidName(name) {
		return memql.ErrInvalidArgument
	}
	if _, err := s.tx.ExecContext(ctx, `INSERT INTO fleet_expected(person,account,began,expires,name) VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(person) DO UPDATE SET account=excluded.account,expires=excluded.expires,name=excluded.name,
 began=CASE WHEN fleet_expected.account=excluded.account AND fleet_expected.expires>excluded.began THEN fleet_expected.began ELSE excluded.began END`,
		a.Person, a.Account, stored(s.now), s.now.Add(expectedFor), name); err != nil {
		return unavailable
	}
	return nil
}

// expectation is how it stands with adding a machine.
type expectation struct {
	Open    bool       `json:"open"`
	Until   *time.Time `json:"until"`
	Name    *string    `json:"name"`
	Command *string    `json:"command"`
	Why     *string    `json:"why"` // why there is no command, as a sentence
	Needs   []string   `json:"needs"`
}

// expected is how it stands for a. The sign-in node may be asked for it, which no
// transaction waits for.
func (p *provider) expected(ctx context.Context, a queue.Actor, _ map[string]any) (any, error) {
	command, why := p.ready(ctx)
	var row expectation
	err := p.open(ctx, a, queue.Machines, func(s *session) (err error) {
		row, err = s.expected(ctx, a)
		return err
	})
	row.Command, row.Why = command, why
	return row, err
}

func (s *session) expected(ctx context.Context, a queue.Actor) (expectation, error) {
	row := expectation{Needs: needs}
	last, err := pressed(ctx, s.tx, a.Person, "")
	if err != nil || last.account != a.Account || !last.until.After(s.now) {
		return row, err
	}
	row.Open, row.Until = true, &last.until
	if last.name != "" {
		row.Name = &last.name
	}
	return row, nil
}

// aPress is one press of "Add machine": in which account, from when until when it
// counts, and what the machine is to be called, or "".
type aPress struct {
	account, name string
	began, until  time.Time
}

// counts is whether a machine that asked at that time can be added by this press
// now. One that asked before is not the one it was meant for: a link that a
// stranger sent would else wait for the person to press.
func (p aPress) counts(asked, now time.Time) bool {
	return p.account != "" && p.until.After(now) && !asked.Before(p.began)
}

// stored is a time as the database keeps it, so that two of them compare the same
// there and here.
func stored(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// pressed is the person's last press. Its account is "" when there is none. lock
// is "FOR UPDATE" for whoever is about to use the press up.
func pressed(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, person, lock string) (aPress, error) {
	var last aPress
	err := db.QueryRowContext(ctx, "SELECT account,began,expires,name FROM fleet_expected WHERE person=$1 "+lock, person).Scan(&last.account, &last.began, &last.until, &last.name)
	if errors.Is(err, sql.ErrNoRows) {
		return aPress{}, nil
	}
	if err != nil {
		return aPress{}, unavailable
	}
	last.began, last.until = last.began.UTC(), last.until.UTC()
	return last, nil
}
