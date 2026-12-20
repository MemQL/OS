package fleet

import (
	"context"
	"encoding/json"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet/queue"
)

func init() {
	discovery.Register(discovery.App{
		RecordType: "machine", Inspect: inspectMachine,
		ID: "fleet", Domain: "fleet", Provider: "fleet", Name: "Fleet",
		Purpose:  "Inspect machines and manage your own.",
		Resource: "app:fleet",
		Check: func(ctx context.Context, r discovery.Request) bool {
			p, ok := r.Engine.IntegrationByName("fleet").(*provider)
			if !ok || p.db == nil {
				return false
			}
			a, err := p.actor(ctx)
			if err != nil || a.Account != r.Session.Account.AccountID || a.Person != r.Session.Person {
				return false
			}
			access, err := p.resolve(ctx, a)
			return err == nil && access.Allows(queue.Read)
		}, Tasks: []discovery.Binding{
			{Channel: "builtin", Operation: "fleetPause", Subject: "machine", Intent: "pause", Effect: "Stop assigning work to this machine.", Shape: "one", RequiresRecord: true,
				Inputs: map[string]string{"id": discovery.Record, "paused": discovery.Fixed}, Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}, Variants: pauseChoice},
			{Channel: "builtin", Operation: "fleetPrivate", Subject: "machine", Intent: "private", Effect: "End sharing for this machine.", Shape: "one", RequiresRecord: true, Confirm: true,
				Inputs: map[string]string{"id": discovery.Record}, Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}, Check: func(ctx context.Context, r discovery.Request) bool {
					m, _ := r.Facts.(machineChoices)
					return m.own && m.shared
				}},
			{Channel: "builtin", Operation: "fleetRevoke", Subject: "machine", Intent: "revoke", Effect: "Disconnect your machine and revoke its credentials.", Shape: "one", RequiresRecord: true, Confirm: true,
				Inputs: map[string]string{"id": discovery.Record}, Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}, Check: ownsMachine},
			{Channel: "builtin", Operation: "fleetManageRevoke", Subject: "machine", Intent: "revoke", Effect: "Revoke the selected account machine.", Shape: "one", RequiresRecord: true, Confirm: true,
				Inputs: map[string]string{"id": discovery.Record}, Outputs: []string{"ok"}, Affects: []string{"fleetMachines"}, Check: func(ctx context.Context, r discovery.Request) bool {
					m, _ := r.Facts.(machineChoices)
					return !m.own && m.manage
				}},
			{
				Channel: "builtin", Operation: "fleetMachines",
				Subject: "machine", Intent: "list",
				Effect: "List machines visible in the current account.", Shape: "many",
				Outputs: []string{"machines"},
			},
			{
				Channel: "builtin", Operation: "fleetRename",
				Subject: "machine", Intent: "rename",
				Effect: "Rename the selected machine.", Shape: "one", RequiresRecord: true,
				Check:   ownsMachine,
				Inputs:  map[string]string{"id": discovery.Record, "name": discovery.Person},
				Outputs: []string{"ok"},
				Affects: []string{"fleetMachines"},
			},
		}})
}

// The ordinary queue transaction also creates an account and sweeps old
// entries. Discovery only reads the selected machine and checks its owner.
func inspectMachine(ctx context.Context, r discovery.Request) any {
	p, ok := r.Engine.IntegrationByName("fleet").(*provider)
	if !ok || p.db == nil {
		return nil
	}
	a, err := p.actor(ctx)
	if err != nil || a.Account != r.Session.Account.AccountID || a.Person != r.Session.Person {
		return nil
	}
	access, err := p.resolve(ctx, a)
	if err != nil || !access.Allows(queue.Machines) && !access.Allows(queue.Manage) {
		return nil
	}
	var data []byte
	var machine queue.StoredMachine
	if p.db.QueryRowContext(ctx, "SELECT payload FROM fleet_machine WHERE account=$1 AND id=$2", a.Account, r.Target.ID).Scan(&data) != nil || json.Unmarshal(data, &machine) != nil {
		return nil
	}
	if machine.Agent != (queue.Agent{Account: a.Account, ID: r.Target.ID}) || machine.Revoked {
		return nil
	}
	return machineChoices{own: machine.Owner == a && access.Allows(queue.Machines), manage: access.Allows(queue.Manage), paused: machine.Paused, shared: machine.Share.Everyone || len(machine.Share.People)+len(machine.Share.Groups) > 0}
}

type machineChoices struct{ own, manage, paused, shared bool }

func ownsMachine(_ context.Context, r discovery.Request) bool {
	m, _ := r.Facts.(machineChoices)
	return m.own
}
func pauseChoice(_ context.Context, r discovery.Request) []discovery.Variant {
	m, _ := r.Facts.(machineChoices)
	if !m.own {
		return nil
	}
	v := discovery.Variant{Fixed: map[string]any{"paused": !m.paused}}
	if m.paused {
		v.Intent = "resume"
		v.Effect = "Allow this machine to receive work again."
	}
	return []discovery.Variant{v}
}
