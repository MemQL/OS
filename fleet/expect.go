package fleet

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/fleet/cockpit"
	"github.com/MemQL/OS/fleet/machine/contract"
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

// systemRow is how a machine of one system is added, and what it has to have to run AI
// models and to be a workbench, in the words a person reads. The program looks for
// itself, on the machine, and says what is missing there.
type systemRow struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Command string `json:"command"`
	In      string `json:"in"` // what the command is typed in
	// Status shows how it stands there. Remove takes MemQL Cockpit away with all that it
	// has downloaded, and RemoveProgram its program alone.
	Status        string   `json:"status"`
	Remove        string   `json:"remove"`
	RemoveProgram string   `json:"removeProgram"`
	Inference     []string `json:"inference"`
	Workbench     []string `json:"workbench"`
}

const aCard = "a graphics card from NVIDIA or AMD with 8 GB of its own memory"

var systems = []systemRow{
	{ID: contract.Mac, Name: "Mac", In: "Terminal",
		Inference: []string{"Apple Silicon", "macOS 14 or later", "16 GB of memory"}, Workbench: []string{"macOS 15 or later", "8 GB of memory"}},
	{ID: contract.Windows, Name: "Windows", In: "PowerShell",
		Inference: []string{"Windows 11, or Windows 10 22H2", aCard, "8 GB of memory"}, Workbench: []string{"Windows 11 23H2 or later, or Windows 10 22H2", "8 GB of memory"}},
	{ID: contract.Linux, Name: "Linux", In: "a terminal",
		Inference: []string{aCard, "8 GB of memory"}, Workbench: []string{"4 GB of memory"}},
}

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
	Open    bool        `json:"open"`
	Until   *time.Time  `json:"until"`
	Name    *string     `json:"name"`
	Systems []systemRow `json:"systems"` // none when there is no command
	Command *string     `json:"command"` // the one for a Mac, and Needs is what that has to have
	Why     *string     `json:"why"`     // why there is no command, as a sentence
	Needs   []string    `json:"needs"`
}

// expected is how it stands for a. The sign-in node may be asked for it, which no
// transaction waits for.
func (p *provider) expected(ctx context.Context, a queue.Actor, _ map[string]any) (any, error) {
	commands, why := p.ready(ctx)
	var row expectation
	err := p.open(ctx, a, queue.Machines, func(s *session) (err error) {
		row, err = s.expected(ctx, a)
		return err
	})
	row.Why = why
	for _, at := range systems {
		if at.Command = commands[at.ID]; at.Command != "" {
			at.Status, at.Remove, at.RemoveProgram = cockpit.Status(at.ID), cockpit.Remove(at.Command, at.ID, false), cockpit.Remove(at.Command, at.ID, true)
			row.Systems = append(row.Systems, at)
		}
	}
	row.Command = orNull(commands[contract.Mac])
	return row, err
}

func (s *session) expected(ctx context.Context, a queue.Actor) (expectation, error) {
	row := expectation{Systems: []systemRow{}, Needs: systems[0].Inference}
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
