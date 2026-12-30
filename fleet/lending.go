package fleet

import (
	"context"
	"slices"
	"strings"

	"github.com/MemQL/Engine/component/auth"
	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet/queue"
	"google.golang.org/grpc/codes"
)

// capability is something that a machine can do. A machine always belongs to the
// person who added it, and Shareable is what they can let others use of it. What
// is not shareable never is, whoever asks. Exists is whether Fleet can do it yet.
// Note is a sentence that a page shows with it.
type capability struct {
	ID, Name          string
	Exists, Shareable bool
	Note              string
}

const inference = "inference"

// noAppYet is said wherever somebody shares: with the capability, to assistants
// and in the words of the touch. Sharing gives the right, and no app here asks
// for a machine of somebody else. Take it out with the first one that does, and
// what follows it in lendSays, and the README's paragraph about it.
const noAppYet = "No app uses shared machines yet."

var capabilities = []capability{
	{inference, "Inference", true, true, noAppYet},
	{"workbench", "Workbench", false, true, ""},
	{"commands", "Commands", false, false, ""},
	{"computer_use", "Computer use", false, false, ""},
	{"apps", "Apps", false, false, ""},
}

// shareable refuses to share, or to stop sharing, anything but what a machine
// can share now. The sharing that Fleet keeps of a machine is that of its
// inference, and nothing else may ever be written there.
func shareable(id string) (capability, error) {
	at := slices.IndexFunc(capabilities, func(c capability) bool { return c.ID == id })
	switch {
	case at < 0:
		return capability{}, memql.ErrInvalidArgument
	case !capabilities[at].Shareable:
		return capability{}, denied
	case !capabilities[at].Exists:
		return capability{}, &memql.BuiltinRefusal{Status: int32(codes.FailedPrecondition), Code: "capability_not_available", Sentence: "fleet has no " + id + " yet"}
	}
	return capabilities[at], nil
}

var done = map[string]bool{"ok": true}

// loan is what somebody asks fleetLend for, once all of it is known to be there.
type loan struct {
	id        queue.Agent
	of        capability
	machine   string   // its name
	about     []string // what the words say of it besides
	to        recipient
	namesakes bool // whether another recipient of that kind is called the same
}

// loan refuses what lend would refuse, and changes nothing. The machine comes
// first: whoever may not lend it learns of nobody.
func (p *provider) loan(ctx context.Context, a queue.Actor, args map[string]any) (loan, error) {
	kind, who := queue.Kind(text(args, "kind")), text(args, "who")
	of, err := shareable(text(args, "capability"))
	l := loan{id: queue.Agent{Account: a.Account, ID: text(args, "id")}, of: of}
	if err != nil {
		return l, err
	}
	if kind != queue.Person && (kind != queue.Group || !groupsBorrow()) || who == "" {
		return l, memql.ErrInvalidArgument
	}
	if err := p.open(ctx, a, queue.Lend, func(s *session) (err error) {
		if !s.q.Lendable(a, l.id, kind, who) {
			return denied
		}
		machine, _ := s.machine(a, l.id)
		l.machine = machine.Name
		l.about, err = s.about(ctx, a, machine)
		return err
	}); err != nil {
		return l, err
	}
	known, err := p.lendingTo(ctx, a)
	if err != nil {
		return l, err
	}
	at := slices.IndexFunc(known, func(r recipient) bool { return r.Kind == kind && r.who == who })
	if at < 0 {
		// Nobody there, somebody in another account and somebody the caller may
		// not see are one answer.
		return l, memql.ErrInvalidArgument
	}
	l.to = known[at]
	l.namesakes = slices.ContainsFunc(known, func(r recipient) bool {
		return r.Kind == kind && r.who != who && r.called() == l.to.called()
	})
	return l, nil
}

func (p *provider) lend(ctx context.Context, a queue.Actor, args map[string]any) (any, error) {
	l, err := p.loan(ctx, a, args)
	if err != nil {
		return nil, err
	}
	return done, p.open(ctx, a, queue.Lend, func(s *session) error {
		if !s.q.Lend(a, l.id, l.to.Kind, l.to.who) {
			return denied
		}
		s.notify = true
		return nil
	})
}

// called is a person or a group as the words name them.
func (r recipient) called() string {
	if r.Kind == queue.Group {
		return "the group " + discovery.Quoted(r.Name, discovery.LongestGroup)
	}
	if r.unnamed {
		return unnamed
	}
	return discovery.Quoted(r.Name, longestName)
}

// unnamed is somebody on the team without a name, as the words name them.
const unnamed = "somebody who has given no name yet"

// placed is the line on somebody of whom the name and the place are all that is told.
func (l loan) placed() string {
	is := map[auth.Place]string{auth.PlaceOwner: "This is the Owner.", auth.PlaceManager: "This is a Manager.", auth.PlaceMember: "This is a team member."}[l.to.place]
	switch {
	case l.namesakes && l.to.unnamed:
		return is + " Somebody else has given no name either, and this may not be the one you mean."
	case l.namesakes:
		return is + " Somebody else has the same name, and this may not be the one you mean."
	case l.to.unnamed:
		return is
	}
	return is + " People choose their own names."
}

func (p *provider) lendSays(ctx context.Context, a queue.Actor, args map[string]any) (any, error) {
	l, err := p.loan(ctx, a, args)
	if err != nil {
		return nil, err
	}
	// How many are in a group is something to know: when somebody joins before the
	// touch, the words are no longer the same, and nothing is lent.
	about, beware := "", ""
	switch {
	case l.to.Kind == queue.Person && l.to.notShown:
		// The address can be anybody's too, so nothing says that this is who they are.
		about, beware = "The address is "+discovery.Quoted(l.to.Detail, longestAddress)+".", " "+discovery.AddressNotShown
	case l.to.place != "":
		about = l.placed()
	case l.to.Kind == queue.Person:
		// People choose their own names. The address is how the account knows them.
		about = "This is " + discovery.Quoted(l.to.Detail, longestAddress) + "."
	case l.namesakes:
		about = "Another group has this name. This one has " + l.to.Detail + " now, and whoever joins it later can use it too."
	default:
		about = "The group has " + l.to.Detail + " now, and whoever joins it later can use it too."
	}
	return words{
		Says:    "Let " + l.to.called() + " use " + strings.ToLower(l.of.Name) + " on " + discovery.Quoted(l.machine, longestName) + "." + beware,
		Details: discovery.Lines(append(l.about, about, noAppYet+" When one does, their requests run here. You can take this back at any time.")),
	}, nil
}

// unlend takes whoever it is given, known to anybody or not: a share whose
// person or group is gone has to go as well.
func (s *session) unlend(a queue.Actor, id queue.Agent, args map[string]any) error {
	kind, who := queue.Kind(text(args, "kind")), text(args, "who")
	if _, err := shareable(text(args, "capability")); err != nil {
		return err
	}
	switch kind {
	case queue.Everyone:
	case queue.Person, queue.Group:
		if who == "" {
			return memql.ErrInvalidArgument
		}
	default:
		return memql.ErrInvalidArgument
	}
	if !s.q.Unlend(a, id, kind, who) {
		return denied
	}
	return nil
}
