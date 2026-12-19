package fleet

import (
	"context"
	"encoding/json"

	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/fleet/queue"
)

func init() {
	discovery.Register(discovery.App{
		RecordType: "machine",
		ID:         "fleet", Domain: "fleet", Provider: "fleet", Name: "Fleet",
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
				Check:   mayRename,
				Inputs:  map[string]string{"id": discovery.Record, "name": discovery.Person},
				Outputs: []string{"ok"},
				Affects: []string{"fleetMachines"},
			},
		}})
}

// The ordinary queue transaction also creates an account and sweeps old
// entries. Discovery only reads the selected machine and checks its owner.
func mayRename(ctx context.Context, r discovery.Request) bool {
	p, ok := r.Engine.IntegrationByName("fleet").(*provider)
	if !ok || p.db == nil {
		return false
	}
	a, err := p.actor(ctx)
	if err != nil || a.Account != r.Session.Account.AccountID || a.Person != r.Session.Person {
		return false
	}
	access, err := p.resolve(ctx, a)
	if err != nil || !access.Allows(queue.Machines) {
		return false
	}
	var data []byte
	var machine queue.StoredMachine
	if p.db.QueryRowContext(ctx, "SELECT payload FROM fleet_machine WHERE account=$1 AND id=$2", a.Account, r.Target.ID).Scan(&data) != nil || json.Unmarshal(data, &machine) != nil {
		return false
	}
	return machine.Agent == (queue.Agent{Account: a.Account, ID: r.Target.ID}) && machine.Owner == a && !machine.Revoked
}
