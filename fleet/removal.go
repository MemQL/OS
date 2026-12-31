package fleet

import (
	"context"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet/queue"
)

// removeSays is for whoever may remove the machine: its owner, and whoever
// manages the fleet. They are the ones that see all of it.
func (p *provider) removeSays(ctx context.Context, a queue.Actor, args map[string]any) (any, error) {
	var machine queue.MachineInfo
	var about []string
	if err := p.open(ctx, a, queue.Machines, func(s *session) (err error) {
		machine, _ = s.machine(a, queue.Agent{Account: a.Account, ID: text(args, "id")})
		if !machine.Whole {
			return denied
		}
		about, err = s.about(ctx, a, machine)
		if err != nil || !machine.Paused {
			return err
		}
		// A manager needs to know the consequence too. Check the owner's
		// ability to finish, independent of today's approval service.
		r, err := s.readWorkstation(s.tx.QueryRowContext(ctx, wsSelect+
			"WHERE account=$1 AND person=$2 AND machine_id=$3", a.Account, machine.Owner.Person, machine.Agent.ID))
		if err != nil {
			return err
		}
		if r != nil && (r.State == "rebuilding" || s.mayResumeEnrollment(machine.Owner, r, p.media)) {
			about = append(about, "Removing it also ends its rebuild.")
		}
		return nil
	}); err != nil {
		return nil, err
	}
	// The program on it keeps the key that no longer opens anything.
	again := "To use it again, you have to disconnect it there too and add it again."
	w := words{Says: "Remove your machine " + discovery.Quoted(machine.Name, longestName) + " from the fleet."}
	if !machine.Mine {
		owner, err := p.naming(ctx)(queue.Person, machine.Owner.Person)
		if err != nil {
			return nil, err
		}
		switch owner {
		case "":
			owner = "somebody who is gone"
		case discovery.NoName:
			owner = unnamed
		default:
			owner = discovery.Quoted(owner, longestName)
		}
		w.Says = "Remove " + discovery.Quoted(machine.Name, longestName) + " from the fleet. It belongs to " + owner + "."
		again = "To use it again, its owner has to disconnect it there too and add it again."
	}
	w.Details = discovery.Lines(append(about, "It gets no more work, and a job it is working on is taken back.", "Nothing is deleted on the machine itself. "+again))
	return w, nil
}
