package fleet

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"regexp"
	"time"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/fleet/machine/contract"
)

// pairing_approval.go -- a machine is added after one touch of a passkey.
//
// The machine asks (join) and gets an address and a number. It shows both, and
// a person types the number there and approves. The machine asks again (joined)
// until they have, and then gets its key, once. Neither request is signed in, so
// each part of the decision rests on something else:
//
//   - who the person is: on their passkey, which only the sign-in node sees;
//   - that a machine is expected, and in which account: on a press of "Add
//     machine" before the machine asked (expect.go);
//   - which machine they have in front of them: on the number that it shows. They
//     type it on the page, which does not show it;
//   - which machine gets the key: on the secret of the one that asked. Its digest
//     is part of what they approve, so no other can fetch the key, not even with
//     the request's id.
//
// Fleet keeps nothing of a request. What was asked comes back with the machine
// and has to give the digest that was approved.

var (
	// busy is said to an address that has sent too much. Its next try may pass.
	busy = errors.New("too many requests")
	// notHere is said where nobody can approve, so that it is no use to ask.
	notHere        = errors.New("adding a machine is not switched on")
	errNotExpected = errors.New("nobody expects this machine")
)

func orBusy(err error) error { return cmp.Or(err, busy) }

// approvals is the part of the Engine's approvals that Fleet uses.
type approvals interface {
	AskAnyone(context.Context, app.ApprovalAsk) (app.PendingApproval, error)
	TakeAnyone(ctx context.Context, id, digest string) (app.ApprovalState, string, error)
}

// adding is what Fleet needs of others to add a machine.
type adding struct {
	approvals approvals                  // nil where this node knows no page to approve on
	noPage    func(context.Context) bool // whether the sign-in node says that it has none
	noProgram func(context.Context) bool // whether the sites node says that it has no Cockpit
	commands  map[string]string          // what a person types on a machine of each system, or nil without an https address
	names     func(ctx context.Context, account, person string) (company, owner string)
	log       *slog.Logger // where a machine that was added is written down
}

// Why there is no command, for the person who wants to add a machine. The page
// shows it as it stands, and so does the shell of whoever types the command.
const (
	noFleet       = "Fleet is not part of what this instance has, so no machine can be added. Ask whoever runs this instance."
	notSwitchedOn = "Adding a machine is not switched on here. Ask whoever runs this instance to switch it on."
	noCockpit     = "This instance has no MemQL Cockpit to hand out, so no machine can be added. Ask whoever runs this instance."
	noHTTPS       = "MemQL Cockpit is handed out over HTTPS only, and this instance has no such address, so no machine can be added. Ask whoever runs this instance."
)

func (a adding) switchedOn(ctx context.Context) bool {
	return a.approvals != nil && !a.noPage(ctx)
}

// appEnded is whether the instance no longer has this app. No machine is added then, and those
// that there are stay paired: their work is refused with the rights of their people, and they ask
// again.
func appEnded() bool { return auth.AppNow("fleet") == auth.AppOff }

// ready are the commands, or else why there are none.
func (a adding) ready(ctx context.Context) (commands map[string]string, why *string) {
	says := notSwitchedOn
	switch {
	case appEnded():
		says = noFleet
	case !a.switchedOn(ctx):
	case a.commands == nil:
		says = noHTTPS
	case a.noProgram(ctx):
		says = noCockpit
	default:
		return a.commands, nil
	}
	return nil, &says
}

// What a machine is told of its request besides what the approval's own states
// say: waiting, declined, ended. not_expected does not say that a press came too
// late: the machine of a stranger would hear that one is open now.
const (
	joinAdded       = "added"
	joinNotExpected = "not_expected" // whoever approved had not pressed "Add machine" in time and before it asked
	joinNotAllowed  = "not_allowed"  // their role may not have machines
)

// How many requests a visitor may send in a minute. A machine that waits asks
// every three seconds, and an office can share one address.
const (
	joinsPerMinute  = 10
	claimsPerMinute = 240
)

var (
	joinProof   = regexp.MustCompile(`\A[0-9a-f]{64}\z`)
	joinSecret  = regexp.MustCompile(`\A[A-Za-z0-9_-]{43}\z`)
	joinRequest = regexp.MustCompile(`\A[A-Za-z0-9_-]{1,200}\z`)
)

type joinAsk struct {
	contract.Facts
	Proof string `json:"proof"`
}
type joinClaim struct {
	contract.Facts
	Request string    `json:"request"`
	Secret  string    `json:"secret"`
	Asked   time.Time `json:"asked"` // as join answered it
}

func (r joinAsk) valid() bool { return r.Plain() && joinProof.MatchString(r.Proof) }
func (r joinClaim) valid() bool {
	return r.Plain() && joinRequest.MatchString(r.Request) && joinSecret.MatchString(r.Secret) && !r.Asked.IsZero()
}

// joinDigest is of exactly what is to be done: this machine, with these facts,
// is added, and its key goes to whoever knows the secret behind the proof. When
// it asked is part of it, so that a machine cannot say that it was later.
func joinDigest(proof string, asked time.Time, f contract.Facts) string {
	b, _ := json.Marshal(struct {
		What  string
		Proof string
		Asked int64
		Facts contract.Facts
	}{"fleet.join.1", proof, asked.UnixMicro(), f})
	return digest(string(b))
}

// join asks whoever opens the page to approve this machine. It does not look
// whether anybody has pressed "Add machine", and the page does not say the name
// that a person chose: whoever asked can open it too, and would learn when to
// send somebody a link, and under which name.
func (p *provider) join(ctx context.Context, visitor string, r joinAsk) (any, error) {
	if p.db == nil {
		return nil, unavailable
	}
	if !p.switchedOn(ctx) {
		return nil, notHere
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if within, err := p.attempt(ctx, "join "+visitor, joinsPerMinute); err != nil || !within {
		return nil, orBusy(err)
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return nil, unavailable
	}
	number, now := fmt.Sprintf("%06d", n), stored(p.now())
	asked, err := p.approvals.AskAnyone(ctx, app.ApprovalAsk{
		Says:    `Add "` + r.Name + `" to your fleet`, // whose company it will be, nobody knows yet
		Details: []string{r.Hardware(), "It joins the company where you pressed Add machine, and gets the name you chose there, if any.", "It will read what is sent to it to work on."},
		Digest:  joinDigest(r.Proof, now, r.Facts), Subject: "fleet.fleetExpect", Number: number,
	})
	if err != nil {
		return nil, unavailable
	}
	return map[string]any{"request": asked.ID, "url": asked.URL, "number": number, "asked": now, "expires": asked.Expires.UTC()}, nil
}

// joinAnswer is what became of a request. The key is in it once.
type joinAnswer struct {
	State   string `json:"state"`
	ID      string `json:"id,omitempty"`
	Key     string `json:"key,omitempty"`
	Name    string `json:"name,omitempty"` // what it is called there
	Company string `json:"company,omitempty"`
	Owner   string `json:"owner,omitempty"`
}

// joined says what became of the machine's request, and adds the machine when it
// was approved. The approval is used up first: whatever goes wrong after it, a
// touch never adds two machines.
func (p *provider) joined(ctx context.Context, visitor string, r joinClaim) (any, error) {
	if p.db == nil || p.approvals == nil {
		return nil, unavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if within, err := p.attempt(ctx, "joined "+visitor, claimsPerMinute); err != nil || !within {
		return nil, orBusy(err)
	}
	state, person, err := p.approvals.TakeAnyone(ctx, r.Request, joinDigest(digest(r.Secret), r.Asked, r.Facts))
	if err != nil {
		return nil, unavailable
	}
	if state != app.ApprovalApproved {
		return joinAnswer{State: string(state)}, nil
	}
	person = memql.BareShortId(person)
	if person == "" {
		return nil, unavailable
	}
	last, err := pressed(ctx, p.db, person, "")
	if err != nil {
		return nil, err
	}
	answer := joinAnswer{State: joinNotExpected}
	// A press that does not count takes as long as none. Else the machine could
	// tell that there is one.
	if !last.counts(r.Asked, p.now()) {
		return answer, nil
	}
	err = p.with(ctx, last.account, func(s *session) error {
		// The press may have been used up, renamed or moved to another account
		// since, and two machines can be approved at the same moment.
		now, err := pressed(ctx, s.tx, person, "FOR UPDATE")
		if err != nil {
			return err
		}
		if now.account != last.account || !now.counts(r.Asked, s.now) {
			return errNotExpected
		}
		name := cmp.Or(now.name, r.Name)
		id, key, err := s.add(ctx, person, name, hardware{Chip: r.Chip, Memory: r.Memory, System: r.System, Version: r.Version})
		if err != nil {
			return err
		}
		if _, err := s.tx.ExecContext(ctx, "DELETE FROM fleet_expected WHERE person=$1", person); err != nil {
			return unavailable
		}
		s.notify = true
		answer = joinAnswer{State: joinAdded, ID: id, Key: key, Name: name}
		return nil
	})
	switch err {
	case nil:
		// The audit trail has the touch and not what came of it. Whoever looks for the
		// machine of a wrong one finds it by the person and the time.
		p.log.Info("a machine was added after a touch", "machine", answer.ID, "account", last.account, "person", person)
		answer.Company, answer.Owner = p.names(ctx, last.account, person)
		return answer, nil
	case errNotExpected:
		return joinAnswer{State: joinNotExpected}, nil
	case denied:
		return joinAnswer{State: joinNotAllowed}, nil
	}
	return nil, unavailable
}
